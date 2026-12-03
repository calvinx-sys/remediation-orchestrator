// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cdc

// cdc_safety.go — fail-closed guardrails + run-scoped cleanup.
//
// The single most important guardrail is refusing to point the replication
// slot at an unintended database. validateReplicationDSN is an exact-match
// host allowlist: with no configuration it admits only the known-local dev
// hosts, and enabling a real environment is a per-env values change
// (cdc_allowed_source_hosts) that REPLACES the local list — so a
// misconfigured connection string fails closed rather than silently
// replicating the wrong cluster, and flipping an environment on is a
// reviewed config diff, never a code edit.
//
// cleanupCDC tears down a RUN's source-side state (the replication slot); the
// deployment-scoped footprint (publication + replica identity) is owned by the
// cdc-clean-source workflow (cdc_prepare.go). Invoked explicitly (control
// route), never automatically.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// localReplicationHosts is the built-in local allowlist, used only when
// cdc_allowed_source_hosts is empty (local dev Postgres only).
// maestro-postgresql is the devcontainer compose service name; the rest are
// loopback forms.
var localReplicationHosts = map[string]bool{
	"localhost":          true,
	"127.0.0.1":          true,
	"::1":                true,
	"maestro-postgresql": true,
}

// validateReplicationDSN fails closed unless the connection string targets an
// allowlisted host. allowedHosts (cdc_allowed_source_hosts) REPLACES the
// built-in local list when non-empty: an explicit, per-environment,
// reviewed-in-values entry is the only way to point CDC at a real cluster.
//
// The string is parsed with pgconn — the SAME grammar the runtime connects
// with (review thread 79efde21): a hand-rolled parser diverges on repeated
// keys (libpq: last occurrence wins), quoted values, URL form, and multi-host
// fallback lists, letting the guard approve a different destination than pgx
// actually dials. EVERY resolved host (primary + fallbacks) must be allowed.
func validateReplicationDSN(connString string, allowedHosts []string) error {
	cfg, err := pgconn.ParseConfig(connString)
	if err != nil {
		return fmt.Errorf("replication DSN does not parse: %w", err)
	}
	hosts := []string{cfg.Host}
	for _, fb := range cfg.Fallbacks {
		hosts = append(hosts, fb.Host)
	}
	for _, host := range hosts {
		if host == "" {
			return fmt.Errorf("replication DSN has no host; refusing")
		}
		lower := strings.ToLower(host)
		if len(allowedHosts) > 0 {
			allowed := false
			for _, a := range allowedHosts {
				if strings.ToLower(strings.TrimSpace(a)) == lower {
					allowed = true
					break
				}
			}
			if !allowed {
				return fmt.Errorf("replication DSN host %q is not in cdc_allowed_source_hosts %v; refusing", host, allowedHosts)
			}
			continue
		}
		if !localReplicationHosts[lower] {
			return fmt.Errorf("replication DSN host %q is not in the built-in local allowlist %v (and cdc_allowed_source_hosts is empty); refusing — enabling a real environment is a per-env values change", host, slices.Sorted(maps.Keys(localReplicationHosts)))
		}
	}
	return nil
}

// evictAndDropSlot terminates any attached walsender, then drops the slot with
// a short retry, verifying it is really gone. A just-cancelled stager's
// walsender can outlive its workflow's closed status by a heartbeat
// round-trip, and pg_drop_replication_slot fails on an active slot — hence
// evict-then-drop; the sub-select form makes a missing slot a no-op, so
// "already gone" is success without special-casing. Shared by operator cleanup
// (cleanupCDC), the manager's drop path (dropSlotAndManifest), and the
// watchdog's L2/L3 drops.
func evictAndDropSlot(ctx context.Context, pool *pgxpool.Pool, slot string) (bool, error) {
	_, _ = pool.Exec(ctx,
		"SELECT pg_terminate_backend(active_pid) FROM pg_replication_slots WHERE slot_name=$1 AND active", slot)
	var lastErr error
	for i := 0; i < 3; i++ {
		_, lastErr = pool.Exec(ctx,
			"SELECT pg_drop_replication_slot(slot_name) FROM pg_replication_slots WHERE slot_name=$1", slot)
		var exists bool
		if qerr := pool.QueryRow(ctx,
			"SELECT EXISTS (SELECT 1 FROM pg_replication_slots WHERE slot_name=$1)", slot).Scan(&exists); qerr == nil && !exists {
			return true, nil
		} else if qerr != nil && lastErr == nil {
			lastErr = qerr
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(time.Second):
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("slot %s still present after drop attempts", slot)
	}
	return false, lastErr
}

// pgObjectInUse is the SQLSTATE pg_drop_replication_slot raises on a slot a
// backend holds.
const pgObjectInUse = "55006"

// dropSlotIfInactive drops the slot only while no walsender holds it, in one
// statement, and never terminates a backend. It is for a slot judged
// unattended by a check made earlier: a walsender that attached since means a
// consumer streams through the slot, so the drop is refused (held) instead of
// forced. The WHERE clause skips a slot that is active when the row is read,
// and pg_drop_replication_slot fails with object_in_use on one acquired after
// that, so a held slot is never removed. A missing slot counts as dropped, as
// in evictAndDropSlot.
func dropSlotIfInactive(ctx context.Context, pool *pgxpool.Pool, slot string) (dropped, held bool, err error) {
	_, dropErr := pool.Exec(ctx,
		"SELECT pg_drop_replication_slot(slot_name) FROM pg_replication_slots WHERE slot_name=$1 AND NOT active", slot)
	after, obsErr := slotObservation(ctx, pool, slot)
	if obsErr != nil {
		return false, false, fmt.Errorf("drop inactive slot %s: outcome not verified: %w", slot, errors.Join(dropErr, obsErr))
	}
	return inactiveDropOutcome(slot, dropErr, after)
}

// inactiveDropOutcome reads the result of dropSlotIfInactive's statement
// against the slot's row afterwards. A slot that is gone is dropped. One still
// present after a statement that matched no row (it was active), or that
// failed with object_in_use (a walsender acquired it between the row's read
// and the drop), is held. One still present after any other failure is an
// error.
func inactiveDropOutcome(slot string, dropErr error, after slotObs) (dropped, held bool, err error) {
	var pgErr *pgconn.PgError
	switch {
	case !after.exists:
		return true, false, nil
	case dropErr == nil, errors.As(dropErr, &pgErr) && pgErr.Code == pgObjectInUse:
		return false, true, nil
	default:
		return false, false, fmt.Errorf("drop inactive slot %s: %w", slot, dropErr)
	}
}

// cleanupCDC drops the run's replication slot. The first return value reports
// whether the slot is really gone, because the caller must not delete the run
// manifest next to a surviving slot (an orphaned WAL-retaining slot nothing
// can re-attach to). Publication/replica identity are NOT touched here —
// they are deployment-scoped (cdc-clean-source). Delta tables/views are
// intentionally left (the user keeps them).
func cleanupCDC(ctx context.Context, pool *pgxpool.Pool, slot string, logger *slog.Logger) (bool, error) {
	gone, err := evictAndDropSlot(ctx, pool, slot)
	if gone {
		logger.Info("cleanup: slot gone", slog.String("slot", slot))
		return true, nil
	}
	logger.Warn("cleanup: slot NOT dropped", slog.String("slot", slot), slog.Any("err", err))
	return false, err
}

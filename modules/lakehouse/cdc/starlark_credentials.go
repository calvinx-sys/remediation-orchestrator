// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// starlark_credentials.go — the credential-lifecycle read of the CDC script surface: days left on the
// module's own Databricks credentials.
package cdc

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"
)

// cdcCredentialStatus is the reminder half of the credential-lifecycle
// program: how long the module's own credentials have left. The PAT's expiry
// comes from the token API (the nearest expiry over the caller's tokens, since
// the API does not say which token is in use), the SP secret's from the
// deployment's configuration (no workspace API exposes it); nothing is rotated
// here and no credential value leaves the module.
type cdcCredentialStatus struct {
	CheckedAt        string `json:"checked_at"`
	PATTokens        int    `json:"pat_tokens"`
	PATNearestExpiry string `json:"pat_nearest_expiry,omitempty"`
	// The three days-left values are null when the expiry is not known (no
	// expiring token listed, no date configured) and negative when the
	// credential expired that many days ago: a reminder must tell "unknown"
	// from "already past".
	PATDaysLeft           *int64 `json:"pat_days_left"`
	PATSource             string `json:"pat_source"`
	PATError              string `json:"pat_error,omitempty"`
	AuthError             bool   `json:"auth_error"`
	SPClientID            string `json:"sp_client_id,omitempty"`
	SPSecretExpiresAt     string `json:"sp_secret_expires_at,omitempty"`
	SPSecretDaysLeft      *int64 `json:"sp_secret_days_left"`
	SPSecretSource        string `json:"sp_secret_source"`
	NearestExpiryDaysLeft *int64 `json:"nearest_expiry_days_left"`
	NearestCredential     string `json:"nearest_credential"`
}

// parseExpiry accepts RFC 3339 or a plain date. An empty value is "not set":
// the zero time and no error. A value in any other form is an error, which
// the configuration's Validate reports at start with the key's name.
func parseExpiry(v string) (time.Time, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return time.Time{}, nil
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02"} {
		if t, err := time.Parse(layout, v); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("%q is neither an RFC 3339 time nor a YYYY-MM-DD date", v)
}

// daysLeft is the whole days from now to t, rounded down, and nil when t is
// not known: 0 for a credential that expires within a day, -1 for one that
// expired less than a day ago, so an expired credential never reads as valid.
func daysLeft(now, t time.Time) *int64 {
	if t.IsZero() {
		return nil
	}
	d := int64(math.Floor(t.Sub(now).Hours() / 24))
	return &d
}

// nearestExpiry picks, among the credentials whose expiry is known, the one
// with the fewest days left; one that already expired is the nearest of all.
func nearestExpiry(pat, sp *int64) (*int64, string) {
	switch {
	case pat != nil && (sp == nil || *pat <= *sp):
		return pat, "pat"
	case sp != nil:
		return sp, "sp_secret"
	default:
		return nil, ""
	}
}

func (mod *Service) cdcScriptCredentialStatusActivity(ctx context.Context, _ cdcScriptNoArgs) (*cdcCredentialStatus, error) {
	now := time.Now().UTC()
	res := &cdcCredentialStatus{CheckedAt: now.Format(time.RFC3339), PATSource: "token API", SPSecretSource: "configuration", SPClientID: mod.cfg.DatabricksClientID}
	patConfigured, err := parseExpiry(mod.cfg.DatabricksPATExpiresAt)
	if err != nil {
		return nil, fmt.Errorf("databricks_pat_expires_at: %w", err)
	}
	spExpiry, err := parseExpiry(mod.cfg.DatabricksClientSecretExpiresAt)
	if err != nil {
		return nil, fmt.Errorf("databricks_client_secret_expires_at: %w", err)
	}
	ctrl := newCDCController(mod.cfg, mod.pool, mod.logger)
	defer ctrl.close()
	sm, err := newSchemaManager(ctrl.databricksConfig(), ctrl.mc.DatabricksPAT, ctrl.logger)
	if err != nil {
		return nil, fmt.Errorf("schema manager: %w", err)
	}
	tokens, terr := sm.listTokens(ctx)
	if terr != nil {
		res.PATError = terr.Error()
		// A caller the API authenticated and does not let list tokens holds a
		// PAT that works: the denied read stays in PATError and is not an
		// authentication error.
		res.AuthError = isAuthError(terr) && !isPermissionDenied(terr)
		if !patConfigured.IsZero() {
			res.PATNearestExpiry = patConfigured.Format(time.RFC3339)
			res.PATDaysLeft = daysLeft(now, patConfigured)
			res.PATSource = "configuration (token API not readable)"
		}
	} else {
		res.PATTokens = len(tokens)
		var nearest time.Time
		for _, tk := range tokens {
			if tk.ExpiryTime <= 0 {
				continue
			}
			t := time.UnixMilli(tk.ExpiryTime).UTC()
			if nearest.IsZero() || t.Before(nearest) {
				nearest = t
			}
		}
		if !nearest.IsZero() {
			res.PATNearestExpiry = nearest.Format(time.RFC3339)
			res.PATDaysLeft = daysLeft(now, nearest)
		}
	}
	if !spExpiry.IsZero() {
		res.SPSecretExpiresAt = spExpiry.Format(time.RFC3339)
		res.SPSecretDaysLeft = daysLeft(now, spExpiry)
	} else {
		res.SPSecretSource = "not configured"
	}
	res.NearestExpiryDaysLeft, res.NearestCredential = nearestExpiry(res.PATDaysLeft, res.SPSecretDaysLeft)
	return res, nil
}

// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/testnames"
)

// PhaseValidators lists the validators whose results count toward a pipeline phase.
type PhaseValidators struct {
	Phase      PhaseType
	Validators []Validator
}

// PipelinePhases identifies the pipeline and the phases covered by a reset.
type PipelinePhases struct {
	Scope PipelineScope
	// Phases begins with the reset target and follows its passing edges to the terminal phase.
	Phases []PhaseValidators
}

// ResetDomainFromPhaseArgs pins the affected phases and exact node selection before Temporal retries the write.
type ResetDomainFromPhaseArgs struct {
	ResetTargets            PipelinePhases
	DomainName              string
	DatacenterNodeIDs       []string
	DatacenterNodeHostnames map[string]string
	CreatedBy               string
	ResetAt                 time.Time
}

// ResetDomainFromPhase records one phase reset across all selected nodes and suites.
// The cutoffs also cover tests without history, so a node never needs a synthetic pass or state row.
func ResetDomainFromPhase(ctx context.Context, db txBeginner, args ResetDomainFromPhaseArgs) error {
	resetTargets := args.ResetTargets
	if err := resetTargets.Scope.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrResetValidation, err)
	}
	if strings.TrimSpace(args.DomainName) == "" || strings.TrimSpace(args.CreatedBy) == "" || args.ResetAt.IsZero() || len(args.DatacenterNodeIDs) == 0 || len(resetTargets.Phases) == 0 {
		return fmt.Errorf("%w: domain, actor, reset time, nodes and phases are required", ErrResetValidation)
	}
	tenant, err := resolveTenantFromContext(ctx)
	if err != nil {
		return err
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err = getNodeStatesForUpdate(ctx, tx, args.DatacenterNodeIDs, resetTargets.Scope); err != nil {
		return err
	}
	phases := make([]string, 0, len(resetTargets.Phases))
	for _, part := range resetTargets.Phases {
		if !part.Phase.Valid() || part.Phase == PhaseNone || len(part.Validators) == 0 {
			return fmt.Errorf("%w: invalid reset phase %q or empty validator list", ErrResetValidation, part.Phase)
		}
		phases = append(phases, string(part.Phase))
		for _, validator := range part.Validators {
			if strings.TrimSpace(validator.ScriptName) == "" || strings.TrimSpace(validator.WorkflowName) == "" {
				return fmt.Errorf("%w: incomplete validator in phase %s", ErrResetValidation, part.Phase)
			}
			err = insertScreentestResets(ctx, tx, args.CreatedBy, insertScreentestResetsArgs{
				Scope: resetTargets.Scope, DatacenterNodeIDs: args.DatacenterNodeIDs, ResetAt: args.ResetAt,
				TestScriptName: validator.ScriptName, TestWorkflowName: testnames.NormalizeTestWorkflowName(validator.WorkflowName),
				SuiteName: validator.SuiteName, ResetPhase: part.Phase,
			})
			if err != nil {
				return err
			}
		}
	}
	target := resetTargets.Phases[0].Phase
	if err = InsertResetTransitions(ctx, tx, resetTargets.Scope, args.DatacenterNodeIDs, args.DatacenterNodeHostnames, args.DomainName, "", args.CreatedBy, target, args.ResetAt); err != nil {
		return err
	}
	if err := rewindNodeStateFromPhase(ctx, tx, tenant, resetTargets.Scope, args.DatacenterNodeIDs, phases, args.ResetAt); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

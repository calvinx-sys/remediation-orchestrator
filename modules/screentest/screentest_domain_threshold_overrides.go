// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
)

// thresholdOverridePhases is the phases the override panel offers. Any phase
// may take an override, so none is filtered out; they are read from the spec
// the store validates against, so the panel offers exactly what it admits
func (m *Module) thresholdOverridePhases(ctx context.Context, scope pipeline.PipelineScope) ([]pipeline.PhaseType, error) {
	phases, err := pipeline.RegisteredSpecPhases(ctx, m.pool, scope)
	if err != nil {
		return nil, err
	}
	names := make([]pipeline.PhaseType, 0, len(phases))
	for _, phase := range phases {
		names = append(names, phase.Name)
	}
	return names, nil
}

// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
)

// Exercises the shared normalization boundary directly rather than through a
// caller, since a caller-level test only proves that one caller works.
func TestValidateThresholdOverridePhasesNormalizesInPlace(t *testing.T) {
	tests := []struct {
		name       string
		spec       bool
		phases     []pipeline.PhaseType
		wantErr    string
		wantPhases []pipeline.PhaseType
	}{
		{
			name:       "lowercase and whitespace normalized",
			phases:     []pipeline.PhaseType{"mnst", " Mrst "},
			wantPhases: []pipeline.PhaseType{pipeline.PhaseMNST, pipeline.PhaseMRST},
		},
		{
			name:    "empty phases rejected",
			phases:  []pipeline.PhaseType{},
			wantErr: "phases are required",
		},
		{
			name:    "unsupported phase rejected after normalization",
			phases:  []pipeline.PhaseType{"snst"},
			wantErr: `phase "SNST" does not support domain threshold overrides`,
		},
		{
			name:    "case-insensitive duplicate rejected",
			phases:  []pipeline.PhaseType{"MNST", "mnst"},
			wantErr: `phase "MNST" is duplicated`,
		},
		{
			name: "spec fast phases", spec: true,
			phases:     []pipeline.PhaseType{"fast_in_domain", " fast_cross_domain ", "wlst"},
			wantPhases: []pipeline.PhaseType{pipeline.PhaseFastInDomain, pipeline.PhaseFastCrossDomain, pipeline.PhaseWLST},
		},
		{name: "main rejects spec phase", phases: []pipeline.PhaseType{pipeline.PhaseFastInDomain}, wantErr: `phase "FAST_IN_DOMAIN" does not support`},
		{name: "spec domain phases", spec: true, phases: []pipeline.PhaseType{"mnst", "mrst", "wlst"}, wantPhases: []pipeline.PhaseType{pipeline.PhaseMNST, pipeline.PhaseMRST, pipeline.PhaseWLST}},
		{name: "spec rejects snst", spec: true, phases: []pipeline.PhaseType{pipeline.PhaseSNST}, wantErr: `phase "SNST" does not support`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scope := pipeline.TouchlessPipelineScope()
			if tt.spec {
				scope = pipeline.TouchlessPipelineSpecScope()
			}
			err := validateThresholdOverridePhases(scope, tt.phases)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("validateThresholdOverridePhases: %v", err)
			}
			if len(tt.phases) != len(tt.wantPhases) {
				t.Fatalf("phases = %v, want %v", tt.phases, tt.wantPhases)
			}
			for i, want := range tt.wantPhases {
				if tt.phases[i] != want {
					t.Errorf("phases[%d] = %q, want %q", i, tt.phases[i], want)
				}
			}
		})
	}
}

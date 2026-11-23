// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// This file defines the screentest pipeline catalog: the touchless pipeline
// scopes and run-selection tags named in code. A cataloged screentest pipeline
// is identified by its script name and entrypoint name. Keeping this catalog in
// the pipeline package keeps Starlark wrappers and the tick from duplicating
// those identity strings; the operator views read the pipeline registry instead
package pipeline

import (
	"fmt"
	"strings"
)

// PipelineID is the stable catalog key, independent of run-selection tags.
type PipelineID string

const (
	// PipelineTouchless is the current touchless screentest pipeline.
	PipelineTouchless PipelineID = "touchless"
	// PipelineTouchlessSpecTesting is the spec-driven pipeline under test
	PipelineTouchlessSpecTesting PipelineID = "touchless-spec-testing"

	// E2ETouchlessPipelineTag selects runs launched by the production Touchless pipeline
	E2ETouchlessPipelineTag = "e2e_touchless_pipeline"
	// E2ETouchlessSpecPipelineTag selects runs launched by the spec-driven pipeline
	E2ETouchlessSpecPipelineTag = "e2e_touchless_spec_pipeline"

	// TouchlessPipelineScriptName and TouchlessPipelineEntrypointName identify
	// the registered touchless pipeline scope
	TouchlessPipelineScriptName         = "e2e_touchless_pipeline.star"
	TouchlessPipelineEntrypointName     = "pipeline_main_live"
	TouchlessPipelineSpecEntrypointName = "pipeline_spec_main"
)

// RegisteredPipeline describes a cataloged screentest pipeline: its scope and
// the tags that select its runs
type RegisteredPipeline struct {
	ID PipelineID
	// RunSelectionTags must all match for a run to contribute to this pipeline.
	RunSelectionTags []string
	Scope            PipelineScope
}

// TouchlessPipelineScope returns the registered scope for the touchless pipeline
func TouchlessPipelineScope() PipelineScope {
	return PipelineScope{
		ScriptName:     TouchlessPipelineScriptName,
		EntrypointName: TouchlessPipelineEntrypointName,
	}
}

// TouchlessPipelineSpecScope returns the spec-driven pipeline's scope
func TouchlessPipelineSpecScope() PipelineScope {
	return PipelineScope{
		ScriptName:     TouchlessPipelineScriptName,
		EntrypointName: TouchlessPipelineSpecEntrypointName,
	}
}

// RegisteredPipelines returns the catalog of pipeline scopes recognized by
// screentest pipeline-scoped update APIs
func RegisteredPipelines() []RegisteredPipeline {
	return []RegisteredPipeline{
		{
			ID:               PipelineTouchless,
			RunSelectionTags: []string{E2ETouchlessPipelineTag},
			Scope:            TouchlessPipelineScope(),
		},
		{
			ID:               PipelineTouchlessSpecTesting,
			RunSelectionTags: []string{E2ETouchlessSpecPipelineTag},
			Scope:            TouchlessPipelineSpecScope(),
		},
	}
}

// IsRegisteredPipelineScope reports whether scope is in the screentest pipeline catalog
//
// TODO: callers outside replay should ask the pipeline registry; the catalog
// turns away a pipeline that registered but is not cataloged
func IsRegisteredPipelineScope(scope PipelineScope) bool {
	for _, registered := range RegisteredPipelines() {
		if registered.Scope == scope {
			return true
		}
	}
	return false
}

func validateRegisteredPipelineScope(scope PipelineScope) error {
	if IsRegisteredPipelineScope(scope) {
		return nil
	}

	known := make([]string, 0, len(RegisteredPipelines()))
	for _, pipeline := range RegisteredPipelines() {
		known = append(known, fmt.Sprintf("%s=%s/%s", pipeline.ID, pipeline.Scope.ScriptName, pipeline.Scope.EntrypointName))
	}
	return fmt.Errorf("unregistered pipeline scope %s/%s; known scopes: %s", scope.ScriptName, scope.EntrypointName, strings.Join(known, ", "))
}

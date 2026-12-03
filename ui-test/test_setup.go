// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package uitest

import (
	"sync"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration"
)

// BeforeEnvStartedSetupFunc returns additional TestOptions to apply BEFORE environment creation.
// This allows test files to configure modules, scripts, simulators, etc.
type BeforeEnvStartedSetupFunc func() []integration.TestOption

// AfterEnvStartedSetupFunc is a function that customizes a TestEnvironment AFTER it has been created.
// Use this for seeding data, running workflows, or any setup that requires the environment to be running.
type AfterEnvStartedSetupFunc func(env *integration.TestEnvironment)

// Registries map test file names (e.g., "monitor.spec.ts") to their setup functions.
// Setup functions are registered via RegisterBeforeEnvStartedSetup/RegisterAfterEnvStartedSetup,
// typically in init() functions.
var (
	beforeEnvStartedSetupRegistry = make(map[string]BeforeEnvStartedSetupFunc)
	afterEnvStartedSetupRegistry  = make(map[string]AfterEnvStartedSetupFunc)
	testFileRegistryMu            sync.RWMutex
)

// playwrightTestDataRegistry holds arbitrary key-value data per test file to be
// forwarded into test-file-mapping.json for Playwright. Populated by
// PassDataToPlaywrightTest from test-file-specific AfterEnvStartedSetup.
var (
	playwrightTestDataRegistry   = make(map[string]map[string]string)
	playwrightTestDataRegistryMu sync.RWMutex
)

// PassDataToPlaywrightTest registers arbitrary key-value data for a test file so it is
// written into test-file-mapping.json and accessible from Playwright via getTestData().
// Call from AfterEnvStartedSetup after the env has produced the values (e.g. workflow IDs).
// Panics if data has already been registered for testFile to prevent silent overwrites.
func PassDataToPlaywrightTest(t *testing.T, testFile string, data map[string]string) {
	if data == nil {
		return
	}
	playwrightTestDataRegistryMu.Lock()
	defer playwrightTestDataRegistryMu.Unlock()
	if _, exists := playwrightTestDataRegistry[testFile]; exists {
		t.Fatalf("PassDataToPlaywrightTest: data for %q is already registered; call this at most once per test file", testFile)
	}
	playwrightTestDataRegistry[testFile] = data
}

// RegisterBeforeEnvStartedSetup registers options to apply BEFORE environment creation.
// Use this when you need to configure modules, start simulators, or add scripts
// that must be available when the environment starts.
//
// Example usage:
//
//	func init() {
//	    RegisterBeforeEnvStartedSetup("agent.spec.ts", func() []integration.TestOption {
//	        llmSim, _ := llmsim.NewLLMSimulator(responses)
//	        llmSim.Start(nil)
//	        return []integration.TestOption{
//	            integration.WithModuleConfig("llm", llmSim.GetModuleConfig()),
//	            integration.WithScript("agent_test.star", script),
//	        }
//	    })
//	}
func RegisterBeforeEnvStartedSetup(testFile string, setup BeforeEnvStartedSetupFunc) {
	testFileRegistryMu.Lock()
	defer testFileRegistryMu.Unlock()
	beforeEnvStartedSetupRegistry[testFile] = setup
}

// RegisterAfterEnvStartedSetup registers a setup function for a specific Playwright test file.
// The testFile should match the Playwright test file name (e.g., "monitor.spec.ts").
// This runs AFTER the environment is created and can be used to seed data or run workflows.
//
// Example usage in monitor.spec.ts.go:
//
//	func init() {
//	    RegisterAfterEnvStartedSetup("monitor.spec.ts", func(env *integration.TestEnvironment) {
//	        // Seed data specific to monitor tests
//	        env.Pool.Exec(...)
//	    })
//	}
func RegisterAfterEnvStartedSetup(testFile string, setup AfterEnvStartedSetupFunc) {
	testFileRegistryMu.Lock()
	defer testFileRegistryMu.Unlock()
	afterEnvStartedSetupRegistry[testFile] = setup
}

// GetBeforeEnvStartedSetup returns the registered before-setup function for a test file, or nil if none exists.
func GetBeforeEnvStartedSetup(testFile string) BeforeEnvStartedSetupFunc {
	testFileRegistryMu.RLock()
	defer testFileRegistryMu.RUnlock()
	return beforeEnvStartedSetupRegistry[testFile]
}

// GetAfterEnvStartedSetup returns the registered after-setup function for a test file, or nil if none exists.
func GetAfterEnvStartedSetup(testFile string) AfterEnvStartedSetupFunc {
	testFileRegistryMu.RLock()
	defer testFileRegistryMu.RUnlock()
	return afterEnvStartedSetupRegistry[testFile]
}

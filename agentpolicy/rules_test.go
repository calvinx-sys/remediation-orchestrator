// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package agentpolicy

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/open-policy-agent/opa/v1/ast"
	"github.com/open-policy-agent/opa/v1/storage/inmem"
	"github.com/open-policy-agent/opa/v1/tester"
)

// TestRegoRuleTests runs the policy's own unit tests (cdc/cdc_test.rego) in
// process, against the embedded rules and the example data document, so they
// run wherever the Go tests run and need no opa binary. It is what `opa test`
// does on this directory.
func TestRegoRuleTests(t *testing.T) {
	modules := map[string]*ast.Module{}
	for _, name := range []string{"cdc/cdc.rego", "cdc/cdc_test.rego"} {
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		module, err := ast.ParseModule(name, string(src))
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		modules[name] = module
	}
	raw, err := os.ReadFile("data.json")
	if err != nil {
		t.Fatal(err)
	}
	var data map[string]any
	if err = json.Unmarshal(raw, &data); err != nil {
		t.Fatalf("parse data.json: %v", err)
	}
	ctx := context.Background()
	store := inmem.NewFromObject(data)
	txn, err := store.NewTransaction(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Abort(ctx, txn)
	results, err := tester.NewRunner().SetStore(store).SetModules(modules).RunTests(ctx, txn)
	if err != nil {
		t.Fatalf("run the rule tests: %v", err)
	}
	passed := 0
	for result := range results {
		switch {
		case result.Error != nil:
			t.Errorf("%s: %v", result.Name, result.Error)
		case result.Fail:
			t.Errorf("%s failed", result.Name)
		case !result.Skip:
			passed++
		}
	}
	// A parse or load mistake must not read as a pass with tests missing. The
	// runner reports one result for every rule it runs as a test (a test with
	// several clauses is one result per clause), so the passed results must be
	// as many as the test rules the parsed modules declare.
	declared := 0
	for _, module := range modules {
		for _, rule := range module.Rules {
			if isTestRule(rule) {
				declared++
			}
		}
	}
	if declared == 0 || passed != declared {
		t.Errorf("%d rule tests passed; the parsed modules declare %d", passed, declared)
	}
}

// isTestRule reports whether the OPA test runner runs a rule as a test. The
// first part of the rule's reference that starts with test_ or todo_test_
// decides: the runner runs a test_ rule and skips a todo_test_ rule.
func isTestRule(rule *ast.Rule) bool {
	for _, term := range rule.Head.Ref().GroundPrefix() {
		var part string
		switch v := term.Value.(type) {
		case ast.Var:
			part = string(v)
		case ast.String:
			part = string(v)
		}
		if strings.HasPrefix(part, tester.SkipTestPrefix) {
			return false
		}
		if strings.HasPrefix(part, tester.TestPrefix) {
			return true
		}
	}
	return false
}

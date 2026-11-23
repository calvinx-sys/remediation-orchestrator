// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package agentpolicy is the agent module's policy engine: Open Policy Agent (OPA) as
// a library. The Rego sources in this directory are compiled into the binary,
// so the rules ship with the release that enforces them; a deployment that must
// run other rules points the engine at a directory of .rego files instead
// (WithRulesDir), read again whenever they change. The data document the rules
// read (tenants, environments, approver groups, allowlists) is a JSON file the
// deployment provides, re-read whenever it changes. There is no
// server, no network path and no second container: a decision is a function
// call, and every failure to obtain one is an error the caller refuses on.
package agentpolicy

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/open-policy-agent/opa/v1/rego"
	"github.com/open-policy-agent/opa/v1/storage"
	"github.com/open-policy-agent/opa/v1/storage/inmem"
)

// The policy sources. A new package is one more file here and one more line in
// the directive; the tests (*_test.rego) and the example data document stay out
// of the binary.
//
//go:embed cdc/cdc.rego
var sources embed.FS

// ErrNoDecision reports that the query evaluated to nothing (no such package or
// rule) or to something other than an object.
var ErrNoDecision = errors.New("policy query returned no decision document")

// Modules returns the embedded policy sources by path, the form the engine
// compiles and the tests inspect.
func Modules() map[string]string {
	out := map[string]string{}
	_ = fs.WalkDir(sources, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".rego") {
			return err
		}
		b, rerr := sources.ReadFile(path)
		if rerr != nil {
			return rerr
		}
		out[path] = string(b)
		return nil
	})
	return out
}

// SourceRevision is a short content hash over the embedded sources, written to
// decision records so a recorded decision names the rules that made it.
func SourceRevision() string { return revisionOf(Modules()) }

// revisionOf hashes a set of policy sources by file name (the base name of each
// path) and content, so the same files give the same hash whether they were
// embedded or loaded from a directory.
func revisionOf(modules map[string]string) string {
	byName := make(map[string]string, len(modules))
	names := make([]string, 0, len(modules))
	for p, src := range modules {
		name := path.Base(p)
		byName[name] = src
		names = append(names, name)
	}
	sort.Strings(names)
	h := sha256.New()
	for _, name := range names {
		h.Write([]byte(name))
		h.Write([]byte{0})
		h.Write([]byte(byName[name]))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// Decision is the policy's answer to one input.
type Decision struct {
	Allow       bool
	DenyReasons []string
	// Answer is the decision of a policy that can be asked before any person:
	// allow, ask or refuse. Empty when the policy answers allow or deny only.
	Answer string
	// Grant names what let a call run without a question, when the policy says
	// so: for a remembered approval its row, its reach, who gave it and its life.
	GrantLayer     string
	GrantID        string
	GrantScope     string
	GrantedBy      string
	GrantedAt      string
	GrantExpiresAt string
	// With the answer ask: the choices a person may be offered for this call,
	// narrowest first; the cluster or environment a wider choice would hold for;
	// and the longest life, in hours, of an approval that is remembered.
	Offer       []string
	Cluster     string
	MaxTTLHours int
	// DecisionID identifies this evaluation in logs and records.
	DecisionID string
	// Revision names what answered: "policy:<source hash> data:<document hash>".
	Revision string
}

// Engine evaluates one decision query over a policy and a data file. The
// policy is the embedded sources or, when a rules directory is set, the *.rego
// files of that directory, which replace the embedded sources entirely. It is
// safe for concurrent use.
type Engine struct {
	query    string
	dataFile string
	rulesDir string
	embedded map[string]string

	mu   sync.Mutex
	snap *snapshot
}

// fileStamp is what the engine remembers about a file to notice a change.
type fileStamp struct {
	size    int64
	modTime time.Time
}

func stampOf(info fs.FileInfo) fileStamp {
	return fileStamp{size: info.Size(), modTime: info.ModTime()}
}

func (s fileStamp) same(o fileStamp) bool { return s.size == o.size && s.modTime.Equal(o.modTime) }

func sameStamps(a, b map[string]fileStamp) bool {
	if len(a) != len(b) {
		return false
	}
	for name, s := range a {
		o, ok := b[name]
		if !ok || !s.same(o) {
			return false
		}
	}
	return true
}

// snapshot is the prepared query for one version of the data file and, with a
// rules directory, one version of its files.
type snapshot struct {
	data  fileStamp
	rules map[string]fileStamp // nil while the embedded sources are in use
	query rego.PreparedEvalQuery
	rev   string // "policy:<source hash> data:<document hash>"
}

// Option configures an Engine.
type Option func(*Engine)

// WithRulesDir makes the engine load its rules from the *.rego files directly
// in dir (test files, *_test.rego, and dot-files are skipped) instead of the
// embedded sources. The directory replaces the embedded policy as a whole, so
// it must carry every package the query needs. The files are read again
// whenever one of them changes, appears or disappears, so a mounted ConfigMap
// is picked up without a restart; a directory with no .rego file, an unreadable
// file or a policy that does not compile is an error, and every decision fails
// closed until it is fixed. An empty dir keeps the embedded sources.
func WithRulesDir(dir string) Option { return func(e *Engine) { e.rulesDir = dir } }

// NewEngine returns an engine for query (for example
// "data.maestro.cdc.decision") over dataFile, a JSON object loaded as OPA's
// data root. Nothing is read or compiled here: the policy is compiled and the
// file read at the first decision, and the file is read again whenever its
// size or modification time changes, so a deployment that replaces it (a
// mounted ConfigMap, an edited local file) is picked up without a restart.
// Check reports a policy that does not compile or a file that cannot be read.
func NewEngine(query, dataFile string, opts ...Option) (*Engine, error) {
	if query == "" {
		return nil, errors.New("policy query is empty")
	}
	if dataFile == "" {
		return nil, errors.New("policy data file is empty")
	}
	e := &Engine{query: query, dataFile: dataFile, embedded: Modules()}
	for _, opt := range opts {
		opt(e)
	}
	return e, nil
}

// DataFile returns the path of the data document.
func (e *Engine) DataFile() string { return e.dataFile }

// RulesDir returns the rules directory, or "" when the embedded sources are in use.
func (e *Engine) RulesDir() string { return e.rulesDir }

// RulesSource names where the rules come from: "embedded" or the directory.
func (e *Engine) RulesSource() string {
	if e.rulesDir == "" {
		return "embedded"
	}
	return e.rulesDir
}

func prepare(ctx context.Context, query string, store storage.Store, modules map[string]string) (rego.PreparedEvalQuery, error) {
	opts := []func(*rego.Rego){rego.Query(query), rego.Store(store)}
	names := make([]string, 0, len(modules))
	for name := range modules {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		opts = append(opts, rego.Module(name, modules[name]))
	}
	return rego.New(opts...).PrepareForEval(ctx)
}

// stampRules lists the rule files of the directory as they are now.
func (e *Engine) stampRules() (map[string]fileStamp, error) {
	entries, err := os.ReadDir(e.rulesDir)
	if err != nil {
		return nil, fmt.Errorf("policy rules directory: %w", err)
	}
	stamps := map[string]fileStamp{}
	var info fs.FileInfo
	for _, ent := range entries {
		name := ent.Name()
		if strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".rego") || strings.HasSuffix(name, "_test.rego") {
			continue
		}
		// Stat follows the symlinks a mounted ConfigMap presents its keys as.
		if info, err = os.Stat(filepath.Join(e.rulesDir, name)); err != nil {
			return nil, fmt.Errorf("policy rules directory: %w", err)
		}
		if info.IsDir() {
			continue
		}
		stamps[name] = stampOf(info)
	}
	if len(stamps) == 0 {
		return nil, fmt.Errorf("policy rules directory %s has no .rego files", e.rulesDir)
	}
	return stamps, nil
}

func (e *Engine) readRules(stamps map[string]fileStamp) (map[string]string, error) {
	modules := make(map[string]string, len(stamps))
	for name := range stamps {
		b, err := os.ReadFile(filepath.Join(e.rulesDir, name))
		if err != nil {
			return nil, fmt.Errorf("policy rules directory: %w", err)
		}
		modules[name] = string(b)
	}
	return modules, nil
}

// load returns the prepared query and the revision for the files as they are
// now, reading and compiling only when something changed since the last
// decision.
func (e *Engine) load(ctx context.Context) (rego.PreparedEvalQuery, string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	st, err := os.Stat(e.dataFile)
	if err != nil {
		return rego.PreparedEvalQuery{}, "", fmt.Errorf("policy data file: %w", err)
	}
	data := stampOf(st)
	var stamps map[string]fileStamp
	if e.rulesDir != "" {
		if stamps, err = e.stampRules(); err != nil {
			return rego.PreparedEvalQuery{}, "", err
		}
	}
	if e.snap != nil && e.snap.data.same(data) && sameStamps(e.snap.rules, stamps) {
		return e.snap.query, e.snap.rev, nil
	}
	raw, err := os.ReadFile(e.dataFile)
	if err != nil {
		return rego.PreparedEvalQuery{}, "", fmt.Errorf("policy data file: %w", err)
	}
	var doc map[string]any
	if err = json.Unmarshal(raw, &doc); err != nil {
		return rego.PreparedEvalQuery{}, "", fmt.Errorf("policy data file %s is not a JSON object: %w", e.dataFile, err)
	}
	modules := e.embedded
	if e.rulesDir != "" {
		if modules, err = e.readRules(stamps); err != nil {
			return rego.PreparedEvalQuery{}, "", err
		}
	}
	pq, err := prepare(ctx, e.query, inmem.NewFromObject(doc), modules)
	if err != nil {
		return rego.PreparedEvalQuery{}, "", fmt.Errorf("compile policy (%s) with %s: %w", e.RulesSource(), e.dataFile, err)
	}
	sum := sha256.Sum256(raw)
	e.snap = &snapshot{data: data, rules: stamps, query: pq, rev: "policy:" + revisionOf(modules) + " data:" + hex.EncodeToString(sum[:])[:12]}
	return pq, e.snap.rev, nil
}

// Check compiles the policy and loads the data file now and returns the
// revision the engine would record, so a misconfiguration can be reported
// before the first decision.
func (e *Engine) Check(ctx context.Context) (string, error) {
	_, rev, err := e.load(ctx)
	if err != nil {
		return "", err
	}
	return rev, nil
}

// Decide evaluates the query for input. Every failure to obtain a decision (no
// data file, a malformed document, an undefined query, a cancelled or expired
// context) is an error, so the caller can fail closed.
func (e *Engine) Decide(ctx context.Context, input map[string]any) (*Decision, error) {
	// A context that is already done is an error before anything is evaluated:
	// the evaluator notices a cancellation only through a watcher goroutine, and
	// a short evaluation can finish before that goroutine runs, so without this
	// check the same call sometimes returned a decision and sometimes an error.
	if cerr := ctx.Err(); cerr != nil {
		return nil, fmt.Errorf("evaluate policy: %w", cerr)
	}
	pq, rev, err := e.load(ctx)
	if err != nil {
		return nil, err
	}
	rs, err := pq.Eval(ctx, rego.EvalInput(input))
	if err != nil {
		return nil, fmt.Errorf("evaluate policy: %w", err)
	}
	if len(rs) == 0 || len(rs[0].Expressions) == 0 {
		return nil, ErrNoDecision
	}
	doc, ok := rs[0].Expressions[0].Value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%w: %s is not an object", ErrNoDecision, e.query)
	}
	d := &Decision{DecisionID: uuid.NewString(), Revision: rev}
	d.Allow, _ = doc["allow"].(bool)
	d.Answer, _ = doc["answer"].(string)
	if grant, ok := doc["grant"].(map[string]any); ok {
		d.GrantLayer, _ = grant["layer"].(string)
		d.GrantID, _ = grant["id"].(string)
		d.GrantScope, _ = grant["scope"].(string)
		d.GrantedBy, _ = grant["granted_by"].(string)
		d.GrantedAt, _ = grant["granted_at"].(string)
		d.GrantExpiresAt, _ = grant["expires_at"].(string)
	}
	if offer, ok := doc["offer"].([]any); ok {
		for _, o := range offer {
			if s, ok := o.(string); ok {
				d.Offer = append(d.Offer, s)
			}
		}
	}
	d.Cluster, _ = doc["cluster"].(string)
	switch hours := doc["max_ttl_hours"].(type) {
	case json.Number:
		if n, err := hours.Int64(); err == nil {
			d.MaxTTLHours = int(n)
		}
	case float64:
		d.MaxTTLHours = int(hours)
	}
	if reasons, ok := doc["deny_reasons"].([]any); ok {
		for _, r := range reasons {
			if s, ok := r.(string); ok {
				d.DenyReasons = append(d.DenyReasons, s)
			}
		}
	}
	return d, nil
}

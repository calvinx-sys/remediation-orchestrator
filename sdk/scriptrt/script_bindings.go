// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Every script gets its own module bindings, but most scripts use only a small
// part of the catalog. Building the whole catalog for each script wastes
// memory, especially when scripts load other scripts.
//
// Module setup and signature validation run for every file. Once Starlark
// resolves the names in the file, execFile builds namespaces and function
// wrappers only for the named modules the file uses.

package scriptrt

import (
	"fmt"
	"maps"
	"slices"
	"sync"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/wfutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlarkstruct"
)

type predeclaredBinding struct {
	value    starlark.Value
	members  []moduleMember
	isModule bool // An empty module still exposes a Starlark struct.
}

type moduleMember struct {
	name  string
	value starlark.Value
	fn    preparedStarFn
}

// moduleBindingBuffers holds the declarations from every named NRO module
// available to one script. Starlark handles the script's own functions and globals.
//
// Each module appends one entry to members for each function or value it exposes.
// Each function's fn.params points to its own portion of the parameter buffer,
// one entry per declared argument. The loader can reuse both buffers across
// scripts without allocating separate storage for each module and signature.
type moduleBindingBuffers struct {
	members []moduleMember
	params  []callParam
}

var moduleBindingPool = sync.Pool{New: func() any {
	return new(moduleBindingBuffers)
}}

// execFile runs the script with its referenced bindings and freezes its globals
// so they can be safely shared with scripts that load it.
func (s *Session) execFile() (starlark.StringDict, error) {
	program, predeclared, err := s.compileScript()
	if err != nil {
		return nil, err
	}
	globals, err := program.Init(s.getThread(), predeclared)
	globals.Freeze()
	if err != nil {
		return nil, fmt.Errorf("couldn't exec file: %w", err)
	}
	return globals, nil
}

// compileScript prepares the available bindings and uses the resolver to
// select those the compiled script needs.
func (s *Session) compileScript() (*starlark.Program, starlark.StringDict, error) {
	buffers := moduleBindingPool.Get().(*moduleBindingBuffers)
	// Release the buffers before execution can trigger a nested load.
	defer buffers.release()
	available, err := s.prepareScriptBindings(buffers)
	if err != nil {
		return nil, nil, fmt.Errorf("error loading builtins: %w", err)
	}

	// The resolver also sees references in functions that run after initialization.
	predeclared := make(starlark.StringDict)
	_, program, err := starlark.SourceProgramOptions(fileOptions, s.script.Name, s.script.Contents, func(name string) bool {
		_, ok := available[name]
		if ok {
			predeclared[name] = nil
		}
		return ok
	})
	if err != nil {
		return nil, nil, fmt.Errorf("couldn't exec file: %w", err)
	}
	for name := range wfutil.Iterate(predeclared) {
		predeclared[name] = available[name].toStarValue(s.rt, name)
	}
	return program, predeclared, nil
}

// prepareScriptBindings collects the names NRO supplies to the script.
// Setup and custom conversions can modify the script, so both must finish
// before the compiler reads its source.
func (s *Session) prepareScriptBindings(buffers *moduleBindingBuffers) (map[string]predeclaredBinding, error) {
	s.rt.moduleMu.RLock()
	defer s.rt.moduleMu.RUnlock()

	bindings := make(map[string]predeclaredBinding)
	for _, modules := range [][]Module{s.rt.builtinModules, s.additionalBuiltinModules} {
		for _, module := range modules {
			for name, declaration := range wfutil.Iterate(module.ToStarDict(s, s.logger)) {
				value, err := declaration.ToStarValue(s.rt, name)
				if err != nil {
					return nil, fmt.Errorf("error in %s: %w", name, err)
				}
				bindings[name] = predeclaredBinding{value: value}
			}
		}
	}

	allNamedModules := maps.Clone(s.rt.namedModules)
	maps.Copy(allNamedModules, s.additionalNamedModules)

	for moduleName, module := range wfutil.Iterate(s.additionalNamedModules) {
		if hasStarTypes, ok := module.(HasStarTypes); ok {
			for _, starType := range hasStarTypes.StarTypes() {
				s.rt.registerStarType(moduleName, starType)
			}
		}
	}

	for name, module := range wfutil.Iterate(allNamedModules) {
		binding, err := buffers.prepareModule(s.rt, name, module.ToStarDict(s, s.logger))
		if err != nil {
			return nil, err
		}
		bindings[name] = binding
	}

	for name, value := range wfutil.Iterate(CoreStarlarkBuiltins()) {
		bindings[name] = predeclaredBinding{value: value}
	}
	bindings["result"] = predeclaredBinding{value: starlark.NewBuiltin("result", makeResult)}
	bindings["ok"] = predeclaredBinding{value: starlark.NewBuiltin("ok", makeOk)}
	bindings["err"] = predeclaredBinding{value: starlark.NewBuiltin("err", makeErr)}
	bindings["param"] = predeclaredBinding{value: MakeParamBuiltin()}
	return bindings, nil
}

// release clears references to session data before returning the buffers for
// reuse. Oversized buffers are left for garbage collection.
func (b *moduleBindingBuffers) release() {
	if cap(b.members) > 1024 || cap(b.params) > 4096 {
		return
	}
	clear(b.members)
	clear(b.params)
	b.members = b.members[:0]
	b.params = b.params[:0]
	moduleBindingPool.Put(b)
}

// prepareModule captures this module's functions and defaults during setup,
// before another module can change the declarations. Wrappers can then wait
// until compilation tells us whether the script uses the module.
func (b *moduleBindingBuffers) prepareModule(rt *Runtime, name string, declarations StarDict) (predeclaredBinding, error) {
	start := len(b.members)
	b.members = slices.Grow(b.members, len(declarations))
	for memberName, declaration := range wfutil.Iterate(declarations) {
		member := moduleMember{name: memberName}
		var err error
		if fn, ok := declaration.(*starFn); ok {
			offset, count := len(b.params), len(fn.params)
			b.params = slices.Grow(b.params, count)[:offset+count]
			member.fn, err = fn.prepare(rt, b.params[offset:])
		} else {
			member.value, err = declaration.ToStarValue(rt, name+"."+memberName)
		}
		if err != nil {
			return predeclaredBinding{}, fmt.Errorf("error in %s: %w", memberName, err)
		}
		b.members = append(b.members, member)
	}
	return predeclaredBinding{isModule: true, members: b.members[start:]}, nil
}

// toStarValue returns the value for a referenced name. A reference to a named
// module exposes all of its members, including ones accessed through getattr.
func (b predeclaredBinding) toStarValue(rt *Runtime, name string) starlark.Value {
	if !b.isModule {
		return b.value
	}
	members := make(starlark.StringDict, len(b.members))
	for _, member := range b.members {
		value := member.value
		if member.fn.gofn.IsValid() {
			fn := member.fn
			// The callable keeps its signature after the loader reuses the buffers.
			fn.params = slices.Clone(fn.params)
			value = fn.builtin(rt, name+"."+member.name)
		}
		members[member.name] = value
	}
	return starlarkstruct.FromStringDict(starlarkstruct.Default, members)
}

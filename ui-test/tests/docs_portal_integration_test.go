// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package uitest

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bazelbuild/rules_go/go/runfiles"
	"github.com/neilotoole/slogt"
)

type docsPlaywrightPaths struct {
	nodeJS     string
	playwright string
	chromium   string
	configDir  string
}

type docsTestFileMapping struct {
	TestFiles map[string]docsTestFileConfig `json:"testFiles"`
}

type docsTestFileConfig struct {
	Port    int    `json:"port"`
	BaseURL string `json:"baseURL"`
}

func TestDocsPortalUI(t *testing.T) {
	logger := slogt.New(t)
	specFile := requiredEnvironmentVariable(t, "UI_TEST_SPEC_FILE")
	docsBuildDir := resolveRunfile(t, requiredEnvironmentVariable(t, "DOCS_BUILD_DIR"))
	if resolved, err := filepath.EvalSymlinks(docsBuildDir); err == nil {
		docsBuildDir = resolved
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Failed to allocate docs server port: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	server := &http.Server{
		Handler:           http.FileServer(http.Dir(docsBuildDir)),
		ReadHeaderTimeout: 5 * time.Second,
	}
	serverErrors := make(chan error, 1)
	go func() {
		serverErrors <- server.Serve(listener)
	}()
	t.Cleanup(func() {
		if err := server.Close(); err != nil {
			t.Errorf("Failed to stop docs server: %v", err)
		}
	})

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	verifyDocsServer(t, baseURL)
	logger.Info("Docs portal server started", "url", baseURL)

	paths := resolveDocsPlaywrightPaths(t)
	mappingPath := filepath.Join(paths.configDir, "test-file-mapping.json")
	if err := writeDocsTestFileMapping(mappingPath, specFile, port, baseURL); err != nil {
		t.Fatalf("Failed to write test file mapping: %v", err)
	}
	if err := runDocsPlaywright(t, paths, mappingPath, specFile); err != nil {
		t.Fatalf("Playwright tests failed: %v", err)
	}

	select {
	case err := <-serverErrors:
		if !errors.Is(err, http.ErrServerClosed) {
			t.Fatalf("Docs server failed: %v", err)
		}
	default:
	}
}

func verifyDocsServer(t *testing.T, baseURL string) {
	t.Helper()
	client := &http.Client{Timeout: 5 * time.Second}
	response, err := client.Get(baseURL + "/")
	if err != nil {
		t.Fatalf("Failed to load docs landing page: %v", err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("Docs landing page returned status %d", response.StatusCode)
	}
}

func writeDocsTestFileMapping(path, specFile string, port int, baseURL string) error {
	mapping := docsTestFileMapping{
		TestFiles: map[string]docsTestFileConfig{
			specFile: {
				Port:    port,
				BaseURL: baseURL,
			},
		},
	}
	data, err := json.MarshalIndent(mapping, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal test file mapping: %w", err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write test file mapping: %w", err)
	}
	return nil
}

func runDocsPlaywright(t *testing.T, paths docsPlaywrightPaths, mappingPath, specFile string) error {
	t.Helper()
	args := []string{paths.playwright, "test", specFile}
	if extraArgs := os.Getenv("PLAYWRIGHT_EXTRA_ARGS"); extraArgs != "" {
		parsedArgs, err := parseDocsPlaywrightArgs(extraArgs)
		if err != nil {
			return fmt.Errorf("parse PLAYWRIGHT_EXTRA_ARGS: %w", err)
		}
		args = append(args, parsedArgs...)
	}

	command := exec.Command(paths.nodeJS, args...)
	command.Dir = paths.configDir
	commandEnvironment := []string{
		fmt.Sprintf("PLAYWRIGHT_BROWSERS_PATH=%s/..", paths.chromium),
		fmt.Sprintf("MAESTRO_TEST_MAPPING_FILE=%s", mappingPath),
		fmt.Sprintf("PWTEST_CACHE_DIR=%s", filepath.Join(paths.configDir, ".pw-cache")),
		"FORCE_COLOR=true",
	}
	// On Linux, Bazel supplies the shared libraries and the fonts that Chromium
	// loads, because the Chromium archive does not contain them.
	if sysroot := os.Getenv("CHROMIUM_SYSROOT"); sysroot != "" {
		sysroot = resolveRunfile(t, sysroot)
		commandEnvironment = append(
			commandEnvironment,
			fmt.Sprintf("LD_LIBRARY_PATH=%s", filepath.Join(sysroot, "lib")),
			fmt.Sprintf("FONTCONFIG_FILE=%s", filepath.Join(sysroot, "etc", "fonts", "fonts.conf")),
			fmt.Sprintf("XDG_DATA_HOME=%s", filepath.Join(sysroot, "share")),
		)
	}
	if outputDir := os.Getenv("TEST_UNDECLARED_OUTPUTS_DIR"); outputDir != "" {
		commandEnvironment = append(
			commandEnvironment,
			fmt.Sprintf("PLAYWRIGHT_HTML_REPORT=%s", filepath.Join(outputDir, "playwright-report")),
			fmt.Sprintf("PLAYWRIGHT_JUNIT_OUTPUT_NAME=%s", filepath.Join(outputDir, "test-results", "test.xml")),
		)
	}
	command.Env = append(os.Environ(), commandEnvironment...)
	command.Stdout = os.Stdout
	command.Stderr = os.Stderr

	if err := command.Run(); err != nil {
		if exitError, ok := err.(*exec.ExitError); ok {
			return fmt.Errorf("playwright exited with code %d", exitError.ExitCode())
		}
		return fmt.Errorf("run playwright: %w", err)
	}
	return nil
}

func resolveDocsPlaywrightPaths(t *testing.T) docsPlaywrightPaths {
	t.Helper()
	nodeJS := resolveRunfile(t, requiredEnvironmentVariable(t, "NODEJS_BINARY"))
	chromium := resolveRunfile(t, requiredEnvironmentVariable(t, "CHROMIUM_BROWSER"))
	if resolved, err := filepath.EvalSymlinks(chromium); err == nil {
		chromium = resolved
	}

	playwrightPackage := resolveRunfile(t, requiredEnvironmentVariable(t, "PLAYWRIGHT_NODE_MODULES_DIR"))
	playwright := filepath.Join(playwrightPackage, "cli.js")
	if _, err := os.Stat(playwright); err != nil {
		t.Fatalf("Playwright CLI not found at %s: %v", playwright, err)
	}

	configDir := playwrightPackage
	for range 6 {
		configDir = filepath.Dir(configDir)
	}
	configDir = filepath.Join(configDir, "ui-test")
	if resolved, err := filepath.EvalSymlinks(filepath.Join(configDir, "playwright.config.ts")); err == nil {
		configDir = filepath.Dir(resolved)
	}
	configDir = isolateDocsPlaywrightConfig(t, configDir)

	return docsPlaywrightPaths{
		nodeJS:     nodeJS,
		playwright: playwright,
		chromium:   chromium,
		configDir:  configDir,
	}
}

func isolateDocsPlaywrightConfig(t *testing.T, originalDir string) string {
	t.Helper()
	runDir := t.TempDir()
	entries, err := os.ReadDir(originalDir)
	if err != nil {
		t.Fatalf("Failed to read Playwright config directory: %v", err)
	}
	for _, entry := range entries {
		source := filepath.Join(originalDir, entry.Name())
		destination := filepath.Join(runDir, entry.Name())
		if err := os.Symlink(source, destination); err != nil {
			t.Fatalf("Failed to link Playwright config file %s: %v", entry.Name(), err)
		}
	}
	return runDir
}

func requiredEnvironmentVariable(t *testing.T, name string) string {
	t.Helper()
	value := os.Getenv(name)
	if value == "" {
		t.Fatalf("%s environment variable not set", name)
	}
	return value
}

func resolveRunfile(t *testing.T, runfilePath string) string {
	t.Helper()
	resolver, err := runfiles.New()
	if err != nil {
		t.Fatalf("Failed to create runfiles resolver: %v", err)
	}
	path, err := resolver.Rlocation(runfilePath)
	if err != nil {
		t.Fatalf("Failed to resolve runfile %q: %v", runfilePath, err)
	}
	return path
}

func parseDocsPlaywrightArgs(value string) ([]string, error) {
	var args []string
	var current strings.Builder
	var inSingleQuote, inDoubleQuote bool
	for i := 0; i < len(value); i++ {
		character := value[i]
		switch {
		case character == '\'' && !inDoubleQuote:
			inSingleQuote = !inSingleQuote
		case character == '"' && !inSingleQuote:
			inDoubleQuote = !inDoubleQuote
		case character == ' ' && !inSingleQuote && !inDoubleQuote:
			if current.Len() > 0 {
				args = append(args, current.String())
				current.Reset()
			}
		default:
			current.WriteByte(character)
		}
	}
	if inSingleQuote || inDoubleQuote {
		return nil, fmt.Errorf("unclosed quote in args: %s", value)
	}
	if current.Len() > 0 {
		args = append(args, current.String())
	}
	return args, nil
}

// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package uitest

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

func flakyStashDir(specFile string) string {
	return filepath.Join(os.TempDir(), "playwright-flaky-blobs", specFile)
}

// copyZipFiles copies .zip files from srcDir to dstDir.
// dstDir must already exist.
func copyZipFiles(srcDir, dstDir string) (int, error) {
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return 0, err
	}
	copied := 0
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".zip") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(srcDir, entry.Name()))
		if err != nil {
			continue
		}
		if err := os.WriteFile(filepath.Join(dstDir, entry.Name()), data, 0o644); err != nil {
			continue
		}
		copied++
	}
	return copied, nil
}

// stashFlakyBlobs copies blob report zips to a temp directory that survives
// across Bazel flaky retry attempts. Bazel discards TEST_UNDECLARED_OUTPUTS_DIR
// from failed attempts, so we save to /tmp.
func stashFlakyBlobs(logger *slog.Logger, specFile, blobDir string) {
	stashDir := flakyStashDir(specFile)
	if err := os.RemoveAll(stashDir); err != nil {
		logger.Warn("Failed to clean flaky stash dir", "path", stashDir, "error", err)
		return
	}
	if copied, _ := copyZipFiles(blobDir, stashDir); copied > 0 {
		logger.Info("Stashed flaky blob reports for recovery", "count", copied, "stash_dir", stashDir)
	}
}

// recoverFlakyBlobs checks for a stash from a previous failed Bazel attempt
// and copies it into the current attempt's output dir so show-report can
// generate a separate flaky traces report.
func recoverFlakyBlobs(logger *slog.Logger, specFile, outputDir string) {
	stashDir := flakyStashDir(specFile)
	defer os.RemoveAll(stashDir)

	flakyDir := filepath.Join(outputDir, "flaky-blob-report")
	if copied, err := copyZipFiles(stashDir, flakyDir); err == nil && copied > 0 {
		logger.Info("Recovered flaky blob reports from previous attempt", "count", copied, "dest", flakyDir)
	}
}

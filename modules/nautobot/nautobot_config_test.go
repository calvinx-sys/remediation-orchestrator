// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nautobot

import (
	"testing"
)

func TestModuleConfig_Validate(t *testing.T) {
	validURL := "http://example.com"
	validToken := "0123456789012345678901234567890123456789"
	validHTTPTimeout := "60s"
	validPollInterval := "5m"
	invalidURL := "invalid-url"
	invalidToken := "invalid-token"
	invalidHTTPTimeout := "1s"
	invalidPollInterval := "30s"

	tests := []struct {
		name    string
		config  ModuleConfig
		wantErr bool
	}{
		{
			name: "Valid Config - All Fields",
			config: ModuleConfig{
				URL:          validURL,
				Token:        validToken,
				HTTPTimeout:  validHTTPTimeout,
				PollInterval: validPollInterval,
			},
			wantErr: false,
		},
		{
			name: "Valid Config - Optional Fields Empty",
			config: ModuleConfig{
				URL:   validURL,
				Token: validToken,
			},
			wantErr: false,
		},
		{
			name: "Valid Config - Multiple Locations",
			config: ModuleConfig{
				URL:       validURL,
				Token:     validToken,
				Locations: []string{"hall-one", "hall-two"},
			},
			wantErr: false,
		},
		{
			name: "Missing Token",
			config: ModuleConfig{
				URL:          validURL,
				HTTPTimeout:  validHTTPTimeout,
				PollInterval: validPollInterval,
			},
			wantErr: true,
		},
		{
			name: "Missing URL",
			config: ModuleConfig{
				Token:        validToken,
				HTTPTimeout:  validHTTPTimeout,
				PollInterval: validPollInterval,
			},
			wantErr: true,
		},
		{
			name: "Invalid Token",
			config: ModuleConfig{
				URL:          validURL,
				Token:        invalidToken,
				HTTPTimeout:  validHTTPTimeout,
				PollInterval: validPollInterval,
			},
			wantErr: true,
		},
		{
			name: "Invalid URL",
			config: ModuleConfig{
				URL:          invalidURL,
				Token:        validToken,
				HTTPTimeout:  validHTTPTimeout,
				PollInterval: validPollInterval,
			},
			wantErr: true,
		},
		{
			name: "Invalid HTTPTimeout",
			config: ModuleConfig{
				URL:          validURL,
				Token:        validToken,
				HTTPTimeout:  invalidHTTPTimeout,
				PollInterval: validPollInterval,
			},
			wantErr: true,
		},
		{
			name: "Invalid PollInterval",
			config: ModuleConfig{
				URL:          validURL,
				Token:        validToken,
				HTTPTimeout:  validHTTPTimeout,
				PollInterval: invalidPollInterval,
			},
			wantErr: true,
		},
		{
			name: "Invalid HTTPTimeout Format",
			config: ModuleConfig{
				URL:          validURL,
				Token:        validToken,
				HTTPTimeout:  "not-a-duration",
				PollInterval: validPollInterval,
			},
			wantErr: true,
		},
		{
			name: "Invalid PollInterval Format",
			config: ModuleConfig{
				URL:          validURL,
				Token:        validToken,
				HTTPTimeout:  validHTTPTimeout,
				PollInterval: "not-a-duration",
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.config.Validate()
			if (err != nil) != tt.wantErr {
				t.Errorf("ModuleConfig.Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

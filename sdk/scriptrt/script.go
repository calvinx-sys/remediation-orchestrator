// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptrt

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"time"

	"github.com/google/uuid"
)

// Script represents a single script in the system.
type Script struct {
	ID             uuid.UUID  `json:"id"`                    // Unique identifier of the script
	CreatedAt      time.Time  `json:"created_at"`            // Creation timestamp
	Name           string     `json:"name"`                  // Name of the script
	Contents       string     `json:"contents"`              // Script content
	ContentsSHA256 string     `json:"contents_sha256"`       // SHA256 hash of the script content
	Tags           []string   `json:"tags"`                  // Tags for the script
	ArchivedAt     *time.Time `json:"archived_at,omitempty"` // Archived timestamp
	CreatedBy      string     `json:"created_by,omitempty"`  // User who created the script (empty if unknown)
	ArchivedBy     string     `json:"archived_by,omitempty"` // User who archived/deleted the script (empty if unknown)
	TenantUUID     uuid.UUID  `json:"tenant_uuid"`           // Tenant that owns this script
} //@name Script

// UnmarshalJSONFrom decodes a script with the caller's decoder, so options
// such as rejecting unknown fields still apply, then shares its Contents with
// earlier decodes of the same text. Workflow runs get their scripts as decoded
// activity results, so this is where each cached run would otherwise get its
// own copy of the text. Decoding differs from the default in three ways:
// errors name plainScript as their root type, plain encoding/json validates
// each Script once more, and a struct that embeds Script decodes only the
// fields of Script.
func (s *Script) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	type plainScript Script
	if err := jsonv2.UnmarshalDecode(dec, (*plainScript)(s)); err != nil {
		return err
	}
	s.Contents = sharedTexts.intern(s.Contents)
	return nil
}

func ContentsToHash(contents string) string {
	hasher := sha256.New()
	hasher.Write([]byte(contents))
	contentsHash := hex.EncodeToString(hasher.Sum(nil))
	return contentsHash
}

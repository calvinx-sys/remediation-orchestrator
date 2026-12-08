// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptrt

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/google/uuid"
	"go.temporal.io/sdk/converter"
)

func TestScriptDecodeSharesContents(t *testing.T) {
	dataConverter := converter.GetDefaultDataConverter()
	text := "# " + uuid.NewString() + "\n" + strings.Repeat("# decoded from history\n", 512)
	decode := func(tenant uuid.UUID) Script {
		payload, err := dataConverter.ToPayload(Script{Name: "same.star", Contents: text, TenantUUID: tenant, Tags: []string{"first"}})
		if err != nil {
			t.Fatal(err)
		}
		var decoded Script
		if err = dataConverter.FromPayload(payload, &decoded); err != nil {
			t.Fatal(err)
		}
		return decoded
	}
	a, b := decode(uuid.New()), decode(uuid.New())
	if a.Contents != text || unsafe.StringData(a.Contents) != unsafe.StringData(b.Contents) {
		t.Fatal("two decodes of one script text keep separate copies")
	}
	a.Tags[0] = "changed"
	if b.Tags[0] != "first" {
		t.Fatal("decodes share mutable metadata")
	}
}

func TestScriptDecodeMatchesDefault(t *testing.T) {
	archivedAt := time.Date(2026, 12, 7, 1, 2, 3, 0, time.UTC)
	want := Script{
		ID:             uuid.New(),
		CreatedAt:      time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC),
		Name:           "match.star",
		Contents:       "print('match')\n",
		ContentsSHA256: ContentsToHash("print('match')\n"),
		Tags:           []string{"a", "b"},
		ArchivedAt:     &archivedAt,
		CreatedBy:      "creator",
		ArchivedBy:     "archiver",
		TenantUUID:     uuid.New(),
	}
	encoded, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	var got Script
	if err = json.Unmarshal(encoded, &got); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip gave %+v, %v", got, err)
	}

	want.Name = "new.star"
	if err = json.Unmarshal([]byte(`{"name":"new.star"}`), &got); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("decoding a partial object gave %+v, %v", got, err)
	}
	if err = json.Unmarshal([]byte(`null`), &got); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("decoding null gave %+v, %v", got, err)
	}

	var typeErr *json.UnmarshalTypeError
	if err = json.Unmarshal([]byte(`{"contents":42}`), &got); !errors.As(err, &typeErr) || typeErr.Field != "contents" {
		t.Fatalf("a non-string contents gave %v", err)
	}
	strict := json.NewDecoder(strings.NewReader(`{"contnets":"x"}`))
	strict.DisallowUnknownFields()
	if err = strict.Decode(&Script{}); err == nil {
		t.Fatal("a strict decoder accepted an unknown field")
	}
}

func TestTextPoolEvictsLeastRecentlyUsedWithinBounds(t *testing.T) {
	byEntries := newTextPool(1<<10, 2)
	first := byEntries.intern(strings.Repeat("a", 16))
	second := byEntries.intern(strings.Repeat("b", 16))
	if got := byEntries.intern(strings.Clone(first)); unsafe.StringData(got) != unsafe.StringData(first) {
		t.Fatal("an equal text did not return the pooled string")
	}
	byEntries.intern(strings.Repeat("c", 16))
	if _, kept := byEntries.entries[second]; kept || len(byEntries.entries) != 2 {
		t.Fatal("the entry bound did not drop the least recently used text")
	}
	if _, kept := byEntries.entries[first]; !kept {
		t.Fatal("the entry bound dropped a recently used text")
	}

	byBytes := newTextPool(64, 100)
	for _, c := range "abcd" {
		byBytes.intern(strings.Repeat(string(c), 16))
	}
	byBytes.intern(strings.Repeat("e", 40))
	if _, kept := byBytes.entries[strings.Repeat("d", 16)]; !kept || len(byBytes.entries) != 2 || byBytes.bytes != 56 {
		t.Fatalf("the byte bound left %d bytes in %d entries", byBytes.bytes, len(byBytes.entries))
	}

	oversized := strings.Repeat("f", 65)
	if got := byBytes.intern(oversized); unsafe.StringData(got) != unsafe.StringData(oversized) || byBytes.bytes != 56 {
		t.Fatal("a text over the byte bound was pooled")
	}
	if byBytes.intern(""); len(byBytes.entries) != 2 {
		t.Fatal("an empty text was pooled")
	}

	substring := strings.Repeat("g", 1<<20)[:8]
	if got := byBytes.intern(substring); unsafe.StringData(got) == unsafe.StringData(substring) {
		t.Fatal("the pool kept a substring that holds a larger string alive")
	}
}

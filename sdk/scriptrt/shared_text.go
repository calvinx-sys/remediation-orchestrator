// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptrt

import (
	"container/list"
	"strings"
	"sync"
)

// sharedTexts keeps one copy of each script text it is given, within its
// bounds, so the cached workflow runs of a script share its text instead of
// each keeping a copy. Empty text and text over the byte bound are not pooled.
// The bounds keep it small after the runs end: a text it drops stays valid for
// its holders, and the next decode of that text costs one more copy, as it
// would without the pool. The key is the text alone because a Go string cannot
// change and a hit returns an equal string, so runs of different tenants can
// share a copy.
var sharedTexts = newTextPool(16<<20, 4096)

type textPool struct {
	mu         sync.Mutex
	entries    map[string]*list.Element
	recent     list.List
	bytes      int
	maxBytes   int
	maxEntries int
}

func newTextPool(maxBytes, maxEntries int) *textPool {
	return &textPool{entries: make(map[string]*list.Element), maxBytes: maxBytes, maxEntries: maxEntries}
}

func (p *textPool) intern(text string) string {
	if text == "" || len(text) > p.maxBytes {
		return text
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if entry := p.entries[text]; entry != nil {
		p.recent.MoveToFront(entry)
		return entry.Value.(string)
	}
	for p.bytes+len(text) > p.maxBytes || len(p.entries) >= p.maxEntries {
		oldest := p.recent.Back()
		old := oldest.Value.(string)
		delete(p.entries, old)
		p.bytes -= len(old)
		p.recent.Remove(oldest)
	}
	// A caller can pass a substring of a larger string, so the pool keeps its
	// own copy and the byte bound counts what the pool keeps alive.
	text = strings.Clone(text)
	p.entries[text] = p.recent.PushFront(text)
	p.bytes += len(text)
	return text
}

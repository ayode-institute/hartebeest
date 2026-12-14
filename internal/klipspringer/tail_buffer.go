// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package klipspringer

import (
	"fmt"
	"strings"
	"sync"
)

// tailBuffer keeps the LAST limit bytes written to it. A child that dies prints
// its reason at the end; keeping the head would keep the banner and drop the
// cause.
type tailBuffer struct {
	mu    sync.Mutex
	limit int
	data  []byte
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.data = append(b.data, p...)
	if b.limit > 0 && len(b.data) > b.limit {
		b.data = b.data[len(b.data)-b.limit:]
	}
	return len(p), nil
}

// suffix renders the tail for an error message: empty when nothing was written,
// otherwise one line naming the child's stderr, bounded and marked when cut.
func (b *tailBuffer) suffix() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	text := strings.TrimSpace(string(b.data))
	if text == "" {
		return ""
	}
	if b.limit > 0 && len(b.data) >= b.limit {
		text = "…" + text
	}
	return fmt.Sprintf(": stderr: %s", text)
}

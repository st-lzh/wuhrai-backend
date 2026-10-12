// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package tools

import (
	"context"

	"github.com/st-lzh/kubelet-wuhrai/pkg/journal"
)

// actorSubject returns the subject (user identifier) attached to the request
// context, or "system" for non-authenticated paths (CLI, MCP, internal calls).
// Used by audit log calls that previously hardcoded "system".
func actorSubject(ctx context.Context) string {
	a := journal.ActorFromContext(ctx)
	if a == nil || a.Subject == "" || a.Method == journal.AuthMethodAnonymous {
		return "system"
	}
	return a.Subject
}

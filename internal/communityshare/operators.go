package communityshare

import (
	"errors"
	"strings"
)

const (
	maxOperators           = 100
	maxOperatorConfigBytes = 4096
)

// OperatorAllowlist stores only an explicitly configured set of Discord user
// IDs. Its only operation is a runtime membership check against the author of
// a new message. No incoming author ID is retained or handed to the bridge.
type OperatorAllowlist struct {
	ids map[string]struct{}
}

// ConfigureOperators keeps legacy disabled operation safe. An enabled bridge
// requires a non-empty, bounded, valid operator ID allowlist; there is never
// an implicit "all authors" fallback.
func ConfigureOperators(enabled bool, raw string) (*OperatorAllowlist, error) {
	if !enabled {
		return nil, nil
	}
	invalid := errors.New("invalid community share operator allowlist")
	if len(raw) > maxOperatorConfigBytes || strings.TrimSpace(raw) == "" {
		return nil, invalid
	}
	ids := make(map[string]struct{})
	for _, entry := range strings.Split(raw, ",") {
		id := strings.TrimSpace(entry)
		if !snowflake.MatchString(id) || len(ids) >= maxOperators {
			return nil, invalid
		}
		if _, duplicate := ids[id]; duplicate {
			return nil, invalid
		}
		ids[id] = struct{}{}
	}
	return &OperatorAllowlist{ids: ids}, nil
}

func (o *OperatorAllowlist) Allows(authorID string) bool {
	if o == nil {
		return false
	}
	_, allowed := o.ids[authorID]
	return allowed
}

package communityshare

import (
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"
)

const (
	MaxRoleHints        = 19
	maxRoleMappings     = 100
	maxRoleMappingBytes = 16 * 1024
)

// Canonical facet values shared with the LP ingress contract. Hints are only
// candidate suggestions; none of these values is official event evidence.
var canonicalRoleHints = map[string]struct{}{
	"category:conference":        {},
	"category:hackathon":         {},
	"category:meetup":            {},
	"support:yes":                {},
	"topic:frontend":             {},
	"topic:backend":              {},
	"topic:infrastructure":       {},
	"topic:mobile":               {},
	"topic:security":             {},
	"region:kansai":              {},
	"region:kanto":               {},
	"region:tokai":               {},
	"region:kyushu":              {},
	"region:hokkaido":            {},
	"region:tohoku":              {},
	"region:hokuriku_koshinetsu": {},
	"region:chugoku_shikoku":     {},
	"region:overseas":            {},
	"format:online":              {},
}

// RoleHintMapping is an immutable local configuration. Actual Discord role
// IDs are used only to match incoming mentions, never added to share jobs.
type RoleHintMapping struct {
	roles map[string]string
}

// ConfigureRoleHints requires consent separate from URL sharing. Disabled
// configuration preserves v1 sharing and ignores any stale mapping.
func ConfigureRoleHints(enabled, acknowledged, sharingEnabled bool, raw string) (*RoleHintMapping, error) {
	if !enabled {
		return nil, nil
	}
	if !acknowledged || !sharingEnabled {
		return nil, errors.New("community role hints require an enabled bridge and explicit acknowledgement")
	}
	if len(raw) > maxRoleMappingBytes {
		return nil, errors.New("invalid community role hint mapping")
	}

	// Decode a bounded JSON object and reject duplicate keys. Do not include
	// raw decoder errors or values in errors, since the configuration is
	// private and the caller can log the returned error.
	invalid := errors.New("invalid community role hint mapping")
	d := json.NewDecoder(strings.NewReader(raw))
	start, err := d.Token()
	if err != nil || start != json.Delim('{') {
		return nil, invalid
	}
	roles := make(map[string]string)
	for d.More() {
		key, err := d.Token()
		id, ok := key.(string)
		if err != nil || !ok || !snowflake.MatchString(id) || len(roles) >= maxRoleMappings {
			return nil, invalid
		}
		if _, duplicate := roles[id]; duplicate {
			return nil, invalid
		}
		value, err := d.Token()
		hint, ok := value.(string)
		if err != nil || !ok {
			return nil, invalid
		}
		if _, allowed := canonicalRoleHints[hint]; !allowed {
			return nil, invalid
		}
		roles[id] = hint
	}
	end, err := d.Token()
	if err != nil || end != json.Delim('}') || len(roles) == 0 {
		return nil, invalid
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, invalid
	}
	return &RoleHintMapping{roles: roles}, nil
}

// Hints returns only configured mention-derived canonical values. No member
// role lookup is needed. Multiple distinct URLs do not identify which link a
// mention describes, so the entire message receives no hints in that case.
func (m *RoleHintMapping) Hints(mentionRoleIDs []string, urlCount int) []string {
	if m == nil || urlCount != 1 {
		return nil
	}
	seen := make(map[string]struct{})
	for _, id := range mentionRoleIDs {
		if hint, configured := m.roles[id]; configured {
			seen[hint] = struct{}{}
		}
	}
	if len(seen) == 0 {
		return nil
	}
	hints := make([]string, 0, len(seen))
	for hint := range seen {
		hints = append(hints, hint)
	}
	sort.Strings(hints)
	return hints
}

func normalizedHints(hints []string) ([]string, error) {
	if len(hints) > MaxRoleHints {
		return nil, errors.New("too many community role hints")
	}
	if len(hints) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(hints))
	for _, hint := range hints {
		if _, allowed := canonicalRoleHints[hint]; !allowed {
			return nil, errors.New("invalid community role hint")
		}
		seen[hint] = struct{}{}
	}
	normalized := make([]string, 0, len(seen))
	for hint := range seen {
		normalized = append(normalized, hint)
	}
	sort.Strings(normalized)
	return normalized, nil
}

package communityshare

import (
	"fmt"
	"strings"
	"testing"
)

func TestConfigureOperators(t *testing.T) {
	const operator = "12345678901234567"
	const second = "23456789012345678"
	var tooMany []string
	for i := 0; i < 101; i++ {
		tooMany = append(tooMany, fmt.Sprintf("1234567890123%05d", i))
	}
	for _, tc := range []struct {
		name      string
		enabled   bool
		raw       string
		wantError bool
	}{
		{"disabled without configuration", false, "", false},
		{"disabled with stale configuration", false, "invalid", false},
		{"one operator", true, operator, false},
		{"two operators", true, operator + ", " + second, false},
		{"missing", true, "", true},
		{"blank", true, "  ", true},
		{"wildcard", true, "*", true},
		{"everyone", true, "@everyone", true},
		{"malformed", true, operator + ",bogus", true},
		{"duplicate", true, operator + "," + operator, true},
		{"trailing separator", true, operator + ",", true},
		{"empty segment", true, operator + ",," + second, true},
		{"too many operators", true, strings.Join(tooMany, ","), true},
		{"oversized", true, strings.Repeat("0", 4097), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o, err := ConfigureOperators(tc.enabled, tc.raw)
			if (err != nil) != tc.wantError {
				t.Fatalf("got %v, wanted error %v", err, tc.wantError)
			}
			if tc.wantError {
				if o != nil || strings.Contains(err.Error(), operator) || o.Allows(operator) {
					t.Fatal("invalid configuration leaked or authorized an operator")
				}
				return
			}
			if !tc.enabled {
				if o != nil || o.Allows(operator) {
					t.Fatal("disabled configuration authorized an operator")
				}
				return
			}
			if !o.Allows(operator) || o.Allows("") || o.Allows("34567890123456789") || o.Allows(" "+operator) {
				t.Fatal("allowlist did not enforce exact operator match")
			}
			if tc.name == "two operators" && !o.Allows(second) {
				t.Fatal("second operator missing")
			}
		})
	}
}

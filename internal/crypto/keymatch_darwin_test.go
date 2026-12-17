//go:build darwin

package crypto

import "testing"

func TestParseCSRUtilStatus(t *testing.T) {
	cases := []struct {
		name           string
		raw            string
		wantStatus     string
		wantRestricted bool
	}{
		{
			name:           "disabled",
			raw:            "System Integrity Protection status: disabled.\n",
			wantStatus:     "disabled",
			wantRestricted: false,
		},
		{
			name:           "enabled",
			raw:            "System Integrity Protection status: enabled.\n",
			wantStatus:     "enabled",
			wantRestricted: true,
		},
		{
			name: "custom debug disabled",
			raw: `System Integrity Protection status: unknown (Custom Configuration).

Configuration:
	Apple Internal: disabled
	Kext Signing: enabled
	Filesystem Protections: enabled
	Debugging Restrictions: disabled
	DTrace Restrictions: enabled
`,
			wantStatus:     "debug_allowed",
			wantRestricted: false,
		},
		{
			name: "custom debug enabled",
			raw: `System Integrity Protection status: unknown (Custom Configuration).

Configuration:
	Kext Signing: disabled
	Debugging Restrictions: enabled
`,
			wantStatus:     "enabled",
			wantRestricted: true,
		},
		{
			name:           "empty",
			raw:            "",
			wantStatus:     "unknown",
			wantRestricted: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotStatus, gotRestricted := ParseCSRUtilStatus(tc.raw)
			if gotStatus != tc.wantStatus || gotRestricted != tc.wantRestricted {
				t.Fatalf("ParseCSRUtilStatus() = (%q, %v), want (%q, %v)", gotStatus, gotRestricted, tc.wantStatus, tc.wantRestricted)
			}
		})
	}
}

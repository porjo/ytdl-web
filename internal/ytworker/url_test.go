package ytworker

import "testing"

func TestValidateURL(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		wantErr bool
	}{
		{name: "https", raw: "https://example.com/watch?v=1"},
		{name: "http", raw: "http://example.com/audio"},
		{name: "empty", raw: "", wantErr: true},
		{name: "option injection", raw: "--exec=id", wantErr: true},
		{name: "file scheme", raw: "file:///etc/passwd", wantErr: true},
		{name: "javascript scheme", raw: "javascript:alert(1)", wantErr: true},
		{name: "missing host", raw: "https:///path", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			u, err := ValidateURL(tt.raw)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("ValidateURL(%q) expected error, got %v", tt.raw, u)
				}
				return
			}
			if err != nil {
				t.Fatalf("ValidateURL(%q) unexpected error: %v", tt.raw, err)
			}
			if u.String() != tt.raw {
				t.Fatalf("ValidateURL(%q) = %q", tt.raw, u.String())
			}
		})
	}
}

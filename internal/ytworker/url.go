package ytworker

import (
	"fmt"
	"net/url"
	"strings"
)

// ValidateURL parses a user-supplied URL and ensures it is safe to pass to
// yt-dlp as a positional argument.
func ValidateURL(raw string) (*url.URL, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, fmt.Errorf("URL is required")
	}
	if strings.HasPrefix(strings.TrimSpace(raw), "-") {
		return nil, fmt.Errorf("URL must not start with '-'")
	}

	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("URL scheme must be http or https")
	}
	if u.Host == "" {
		return nil, fmt.Errorf("URL must include a host")
	}
	return u, nil
}

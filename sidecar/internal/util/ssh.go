package util

import (
	"fmt"
	"net/url"
	"strings"
)

func ParseSSHHost(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("ssh source_uri is required")
	}
	if strings.HasPrefix(trimmed, "ssh://") {
		u, err := url.Parse(trimmed)
		if err != nil {
			return "", fmt.Errorf("invalid ssh uri: %w", err)
		}
		if u.User != nil && u.User.Username() != "" {
			return u.User.Username() + "@" + u.Hostname(), nil
		}
		return u.Hostname(), nil
	}
	if strings.Contains(trimmed, "@") {
		hostPart := trimmed
		if idx := strings.Index(trimmed, ":"); idx > -1 {
			hostPart = trimmed[:idx]
		}
		return hostPart, nil
	}
	return "", fmt.Errorf("unsupported ssh source_uri: %s", raw)
}

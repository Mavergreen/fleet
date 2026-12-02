// Package auth finds the GitHub token. The token is never stored or printed.
package auth

import (
	"errors"
	"fmt"
	"strings"
)

// Token returns GH_TOKEN, then GITHUB_TOKEN, then the existing gh credential lookup.
func Token(getenv func(string) string, run func(name string, args ...string) ([]byte, error)) (string, error) {
	if t := strings.TrimSpace(getenv("GH_TOKEN")); t != "" {
		return t, nil
	}
	if t := strings.TrimSpace(getenv("GITHUB_TOKEN")); t != "" {
		return t, nil
	}
	out, lookupErr := run("gh", "auth", "token")
	if lookupErr == nil {
		if t := strings.TrimSpace(string(out)); t != "" {
			return t, nil
		}
	}
	message := "no GitHub token: set GH_TOKEN or GITHUB_TOKEN, or run `gh auth login`"
	if lookupErr != nil {
		return "", fmt.Errorf("%s (credential lookup: %w)", message, lookupErr)
	}
	return "", errors.New(message)
}

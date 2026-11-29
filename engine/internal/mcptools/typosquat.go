package mcptools

import (
	"sort"
	"strings"

	"github.com/lelu-ai/lelu/engine/internal/injection"
)

// TyposquatReason identifies why an incoming MCP server name was flagged.
type TyposquatReason string

const (
	TyposquatConfusableSpoof TyposquatReason = "confusable_spoof"
	TyposquatEditDistance1   TyposquatReason = "edit_distance_1"
)

// TyposquatResult is the outcome of comparing an incoming MCP server name
// against the caller's set of trusted servers.
type TyposquatResult struct {
	Flagged              bool            `json:"flagged"`
	IncomingServer       string          `json:"incoming_server,omitempty"`
	MatchedTrustedServer string          `json:"matched_trusted_server,omitempty"`
	Reason               TyposquatReason `json:"reason,omitempty"`
	EditDistance         int             `json:"edit_distance,omitempty"`
}

// serverSkeleton folds confusables/case and strips common visual separators
// ("-", "_", ".", "/") so visually equivalent spoofs such as "git_hub" vs
// "git-hub" or Cyrillic lookalikes ("gіthub" vs "github") collide.
func serverSkeleton(name string) string {
	folded := strings.TrimSpace(injection.NormalizeConfusables(name))
	var b strings.Builder
	b.Grow(len(folded))
	for _, r := range folded {
		switch r {
		case '-', '_', '.', '/':
			continue
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// CheckServerTyposquat flags incoming when it is not itself in trustedServers
// but either:
//  1. Folds to the same confusable/case/separator skeleton as a trusted server
//     (e.g. Cyrillic 'і' in "gіthub" vs "github", or "git_hub" vs "git-hub").
//  2. Lies within Damerau-Levenshtein edit distance 1 of a trusted server
//     (one substitution, insertion, deletion, or adjacent transposition).
func CheckServerTyposquat(incoming string, trustedServers []string) TyposquatResult {
	clean := strings.TrimSpace(incoming)
	if clean == "" || len(trustedServers) == 0 {
		return TyposquatResult{IncomingServer: clean}
	}

	trustedSet := make(map[string]struct{}, len(trustedServers))
	sortedTrusted := make([]string, 0, len(trustedServers))
	for _, s := range trustedServers {
		t := strings.TrimSpace(s)
		if t == "" {
			continue
		}
		if _, dup := trustedSet[t]; dup {
			continue
		}
		trustedSet[t] = struct{}{}
		sortedTrusted = append(sortedTrusted, t)
	}
	if _, exact := trustedSet[clean]; exact {
		return TyposquatResult{IncomingServer: clean}
	}
	sort.Strings(sortedTrusted)

	inFolded := strings.TrimSpace(injection.NormalizeConfusables(clean))
	inSkel := serverSkeleton(clean)

	// Pass 1: confusable / case / separator spoof (highest precision match).
	for _, trusted := range sortedTrusted {
		tFolded := strings.TrimSpace(injection.NormalizeConfusables(trusted))
		tSkel := serverSkeleton(trusted)
		if inFolded == tFolded || (inSkel != "" && inSkel == tSkel) {
			return TyposquatResult{
				Flagged:              true,
				IncomingServer:       clean,
				MatchedTrustedServer: trusted,
				Reason:               TyposquatConfusableSpoof,
				EditDistance:         0,
			}
		}
	}

	// Pass 2: Damerau-Levenshtein edit distance == 1 on folded server names.
	for _, trusted := range sortedTrusted {
		tFolded := strings.TrimSpace(injection.NormalizeConfusables(trusted))
		dist := injection.DamerauLevenshtein(inFolded, tFolded)
		if dist == 1 {
			return TyposquatResult{
				Flagged:              true,
				IncomingServer:       clean,
				MatchedTrustedServer: trusted,
				Reason:               TyposquatEditDistance1,
				EditDistance:         dist,
			}
		}
	}

	return TyposquatResult{IncomingServer: clean}
}

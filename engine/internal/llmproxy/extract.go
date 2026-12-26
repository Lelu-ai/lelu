package llmproxy

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/lelu-ai/lelu/engine/internal/confidence"
)

// ExtractedSignal is the confidence data extracted from a real upstream LLM
// provider HTTP response body.
type ExtractedSignal struct {
	Confidence float64
	Provider   string
	Model      string
	ResponseID string
	TokenCount int
}

// ExtractFromResponse inspects an upstream provider JSON response body and
// extracts a real confidence score using internal/confidence.
//
// providerHint may be "openai", "bedrock", or "" / "auto" (auto-detect from
// path and response shape). Returns (sig, true, nil) when a usable token-level
// signal was found, (zero, false, nil) when the response does not include
// log-probs/probabilities, or an error when the signal is present but invalid.
func ExtractFromResponse(providerHint, reqPath string, headers http.Header, body []byte) (ExtractedSignal, bool, error) {
	if len(body) == 0 {
		return ExtractedSignal{}, false, nil
	}

	hint := strings.ToLower(strings.TrimSpace(providerHint))
	if hint == "" || hint == "auto" {
		hint = detectProvider(reqPath, headers)
	}

	switch hint {
	case string(confidence.ProviderOpenAI):
		return extractOpenAI(body)
	case string(confidence.ProviderBedrock):
		return extractBedrock(reqPath, headers, body)
	default:
		// Try OpenAI first, then Bedrock.
		if sig, ok, err := extractOpenAI(body); ok || err != nil {
			return sig, ok, err
		}
		return extractBedrock(reqPath, headers, body)
	}
}

func detectProvider(reqPath string, headers http.Header) string {
	p := strings.ToLower(reqPath)
	if strings.Contains(p, "/model/") && (strings.Contains(p, "/converse") || strings.Contains(p, "/invoke")) {
		return string(confidence.ProviderBedrock)
	}
	if headers != nil && (headers.Get("x-amzn-requestid") != "" || headers.Get("X-Amzn-Requestid") != "") {
		return string(confidence.ProviderBedrock)
	}
	if strings.Contains(p, "/v1/chat/completions") || strings.Contains(p, "/v1/completions") {
		return string(confidence.ProviderOpenAI)
	}
	return "auto"
}

// ─── OpenAI Chat Completions & Completions ────────────────────────────────────

type openAIResponse struct {
	ID      string `json:"id"`
	Model   string `json:"model"`
	Choices []struct {
		LogProbs *struct {
			// Chat Completions format: choices[0].logprobs.content[].logprob
			Content []struct {
				Token   string   `json:"token"`
				LogProb *float64 `json:"logprob"`
			} `json:"content"`
			// Legacy Completions format: choices[0].logprobs.token_logprobs[]
			TokenLogProbs []*float64 `json:"token_logprobs"`
		} `json:"logprobs"`
	} `json:"choices"`
}

func extractOpenAI(body []byte) (ExtractedSignal, bool, error) {
	var resp openAIResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return ExtractedSignal{}, false, nil
	}
	var logProbs []float64
	for _, choice := range resp.Choices {
		if choice.LogProbs == nil {
			continue
		}
		for _, tok := range choice.LogProbs.Content {
			if tok.LogProb != nil {
				logProbs = append(logProbs, *tok.LogProb)
			}
		}
		if len(logProbs) == 0 {
			for _, lp := range choice.LogProbs.TokenLogProbs {
				if lp != nil {
					logProbs = append(logProbs, *lp)
				}
			}
		}
		if len(logProbs) > 0 {
			break
		}
	}
	if len(logProbs) == 0 {
		return ExtractedSignal{}, false, nil
	}
	score, err := confidence.ExtractScore(&confidence.Signal{
		Provider:      confidence.ProviderOpenAI,
		TokenLogProbs: logProbs,
	})
	if err != nil {
		return ExtractedSignal{}, false, err
	}
	return ExtractedSignal{
		Confidence: score,
		Provider:   string(confidence.ProviderOpenAI),
		Model:      resp.Model,
		ResponseID: resp.ID,
		TokenCount: len(logProbs),
	}, true, nil
}

// ─── AWS Bedrock Converse & InvokeModel ───────────────────────────────────────

type bedrockResponse struct {
	ID    string `json:"id"`
	Model string `json:"model"`

	// Bedrock Converse / Llama / Titan style: output.message.logprobs or top-level logprobs.
	Output *struct {
		Message *struct {
			LogProbs []struct {
				Token   string   `json:"token"`
				LogProb *float64 `json:"logprob"`
			} `json:"logprobs"`
		} `json:"message"`
	} `json:"output"`

	LogProbs *struct {
		Content []struct {
			Token   string   `json:"token"`
			LogProb *float64 `json:"logprob"`
		} `json:"content"`
	} `json:"logprobs"`

	// InvokeModel flat arrays (Llama / Titan / custom Bedrock models).
	TokenLogProbs           []float64 `json:"token_logprobs"`
	GenerationTokenLogProbs []float64 `json:"generation_token_logprobs"`
	TokenProbabilities      []float64 `json:"token_probabilities"`

	// Cohere Command on Bedrock: generations[].token_likelihoods[].likelihood.
	Generations []struct {
		ID               string `json:"id"`
		TokenLikelihoods []struct {
			Token      string   `json:"token"`
			Likelihood *float64 `json:"likelihood"`
		} `json:"token_likelihoods"`
	} `json:"generations"`
}

func extractBedrock(reqPath string, headers http.Header, body []byte) (ExtractedSignal, bool, error) {
	var resp bedrockResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return ExtractedSignal{}, false, nil
	}

	var logProbs []float64
	var probs []float64

	if resp.Output != nil && resp.Output.Message != nil {
		for _, tok := range resp.Output.Message.LogProbs {
			if tok.LogProb != nil {
				logProbs = append(logProbs, *tok.LogProb)
			}
		}
	}
	if len(logProbs) == 0 && resp.LogProbs != nil {
		for _, tok := range resp.LogProbs.Content {
			if tok.LogProb != nil {
				logProbs = append(logProbs, *tok.LogProb)
			}
		}
	}
	if len(logProbs) == 0 && len(resp.TokenLogProbs) > 0 {
		logProbs = resp.TokenLogProbs
	}
	if len(logProbs) == 0 && len(resp.GenerationTokenLogProbs) > 0 {
		logProbs = resp.GenerationTokenLogProbs
	}
	if len(logProbs) == 0 {
		for _, gen := range resp.Generations {
			for _, tl := range gen.TokenLikelihoods {
				if tl.Likelihood != nil {
					logProbs = append(logProbs, *tl.Likelihood)
				}
			}
			if len(logProbs) > 0 {
				break
			}
		}
	}
	if len(logProbs) == 0 && len(resp.TokenProbabilities) > 0 {
		probs = resp.TokenProbabilities
	}

	if len(logProbs) == 0 && len(probs) == 0 {
		return ExtractedSignal{}, false, nil
	}

	sig := &confidence.Signal{
		Provider:           confidence.ProviderBedrock,
		TokenLogProbs:      logProbs,
		TokenProbabilities: probs,
	}
	score, err := confidence.ExtractScore(sig)
	if err != nil {
		return ExtractedSignal{}, false, err
	}

	tokenCount := len(logProbs)
	if tokenCount == 0 {
		tokenCount = len(probs)
	}
	respID := resp.ID
	if respID == "" && len(resp.Generations) > 0 {
		respID = resp.Generations[0].ID
	}
	if respID == "" && headers != nil {
		respID = headers.Get("x-amzn-requestid")
	}
	model := resp.Model
	if model == "" {
		model = bedrockModelFromPath(reqPath)
	}

	return ExtractedSignal{
		Confidence: score,
		Provider:   string(confidence.ProviderBedrock),
		Model:      model,
		ResponseID: respID,
		TokenCount: tokenCount,
	}, true, nil
}

// bedrockModelFromPath extracts "{modelId}" from "/model/{modelId}/converse"
// or "/model/{modelId}/invoke".
func bedrockModelFromPath(p string) string {
	idx := strings.Index(p, "/model/")
	if idx < 0 {
		return ""
	}
	rest := p[idx+len("/model/"):]
	if slash := strings.IndexByte(rest, '/'); slash > 0 {
		return rest[:slash]
	}
	return rest
}

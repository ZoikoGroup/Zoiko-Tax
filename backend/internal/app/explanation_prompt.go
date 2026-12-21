package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"

	"github.com/zoikogroup/zoikotax/backend/internal/domain/ai"
)

// ExplanationPromptKey names the prompt that writes a use case's explanations,
// so that a template written under one prompt is never served once the prompt
// has changed (ZTAX-AIGOV-REQ-0023: prompt templates are versioned).
//
// It is the AI release train, and, when the cell is given the prompt-profile
// file the Gateway loads, a fingerprint of the use case's prompt: its profile
// id, version and text. A profile id alone is not enough, because a prompt's
// text and version change under one id. The fingerprint is the core's own,
// computed from the same file, so the core knows the prompt has changed
// without waiting for the Gateway to answer a call.
//
// registryPath is the registry both halves load; promptProfilesPath may be
// empty, and then the key is the AI train alone.
func ExplanationPromptKey(trainAI, registryPath, promptProfilesPath string, useCase ai.AiUseCase) (string, error) {
	if promptProfilesPath == "" {
		return "train:" + trainAI, nil
	}
	promptID, err := routedPrompt(registryPath, useCase)
	if err != nil {
		return "", err
	}
	// #nosec G304 -- a path from this process's own configuration.
	raw, err := os.ReadFile(promptProfilesPath)
	if err != nil {
		return "", fmt.Errorf("prompt profiles: %w", err)
	}
	var file struct {
		Profiles []struct {
			ProfileID    string `json:"profile_id"`
			Version      string `json:"version"`
			SystemPrompt string `json:"system_prompt"`
		} `json:"profiles"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		return "", fmt.Errorf("prompt profiles: the file is not a prompt-profile file")
	}
	for _, p := range file.Profiles {
		if p.ProfileID != promptID {
			continue
		}
		if p.Version == "" || p.SystemPrompt == "" {
			return "", fmt.Errorf("prompt profiles: %s has no version or no prompt", promptID)
		}
		h := sha256.New()
		for _, part := range []string{p.ProfileID, p.Version, p.SystemPrompt} {
			h.Write([]byte(part))
			h.Write([]byte{0})
		}
		return "train:" + trainAI + "|" + p.ProfileID + "@" + p.Version + "#" + hex.EncodeToString(h.Sum(nil))[:16], nil
	}
	return "", fmt.Errorf("prompt profiles: no profile %s, which the registry routes %s to", promptID, useCase)
}

// routedPrompt reads the prompt profile the registry routes a use case to.
func routedPrompt(registryPath string, useCase ai.AiUseCase) (string, error) {
	if registryPath == "" {
		return "", fmt.Errorf("prompt profiles: a prompt-profile file needs the AI registry to say which prompt serves %s", useCase)
	}
	// #nosec G304 -- a path from this process's own configuration.
	raw, err := os.ReadFile(registryPath)
	if err != nil {
		return "", fmt.Errorf("ai registry: %w", err)
	}
	var reg struct {
		UseCases []struct {
			UseCaseID string `json:"use_case_id"`
			Route     struct {
				PromptProfile string `json:"prompt_profile"`
			} `json:"route"`
		} `json:"use_cases"`
	}
	if err := json.Unmarshal(raw, &reg); err != nil {
		return "", fmt.Errorf("ai registry: the file is not a registry")
	}
	for _, u := range reg.UseCases {
		if u.UseCaseID == string(useCase) && u.Route.PromptProfile != "" {
			return u.Route.PromptProfile, nil
		}
	}
	return "", fmt.Errorf("ai registry: no prompt is routed for %s", useCase)
}

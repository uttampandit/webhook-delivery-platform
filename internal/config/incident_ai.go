package config

import (
	"errors"
	"net"
	"net/url"
	"strings"
)

const defaultOllamaModel = "qwen3:4b-instruct"

func (settings *Settings) readIncidentAI(lookup func(string) (string, bool)) error {
	provider, _ := lookup("INCIDENT_AI_PROVIDER")
	key, _ := lookup("OPENAI_API_KEY")
	settings.incidentAIProvider = strings.TrimSpace(provider)
	if settings.incidentAIProvider == "" {
		settings.incidentAIProvider = "rules"
		if strings.TrimSpace(key) != "" {
			settings.incidentAIProvider = "openai"
		}
	}
	switch settings.incidentAIProvider {
	case "rules":
		return nil
	case "openai":
		settings.openAIAPIKey = strings.TrimSpace(key)
		return nil
	case "ollama":
		address, _ := lookup("OLLAMA_URL")
		model, _ := lookup("OLLAMA_MODEL")
		settings.ollamaURL = strings.TrimSpace(address)
		if settings.ollamaURL == "" {
			settings.ollamaURL = "http://127.0.0.1:11434"
			if settings.runMode == RunModeCompose {
				settings.ollamaURL = "http://host.docker.internal:11434"
			}
		}
		if !validOllamaURL(settings.ollamaURL) {
			return errors.New("OLLAMA_URL must be an HTTP origin on loopback or host.docker.internal")
		}
		settings.ollamaURL = strings.TrimSuffix(settings.ollamaURL, "/")
		settings.ollamaModel = strings.TrimSpace(model)
		if settings.ollamaModel == "" {
			settings.ollamaModel = defaultOllamaModel
		}
		return nil
	default:
		return errors.New("INCIDENT_AI_PROVIDER must be rules, openai, or ollama")
	}
}

func validOllamaURL(address string) bool {
	origin, err := url.Parse(address)
	if err != nil || origin.Scheme != "http" || origin.User != nil ||
		(origin.Path != "" && origin.Path != "/") || origin.RawQuery != "" ||
		origin.ForceQuery || origin.Fragment != "" {
		return false
	}
	host := strings.ToLower(origin.Hostname())
	return host == "localhost" || host == "host.docker.internal" || net.ParseIP(host).IsLoopback()
}

package settings

import (
	"errors"
	"os"

	"yobo/server/internal/workspace"
)

type Settings struct {
	Workdir         string            `json:"workdir"`
	Theme           string            `json:"theme"`
	Language        string            `json:"language"`
	CodexPath       string            `json:"codexPath"`
	DeepSeekPath    string            `json:"deepseekPath"`
	QoderPath       string            `json:"qoderPath"`
	AntigravityPath string            `json:"antigravityPath,omitempty"`
	OpencodePath    string            `json:"opencodePath"`
	ACPPaths        map[string]string `json:"acpPaths,omitempty"`
	DefaultEngine   string            `json:"defaultEngine"`
}

func (s Settings) Validated() (Settings, error) {
	path, err := workspace.Directory(s.Workdir)
	if err != nil {
		return Settings{}, err
	}
	s.Workdir = path
	if s.Theme != "light" && s.Theme != "dark" && s.Theme != "system" {
		return Settings{}, errors.New("Invalid theme.")
	}
	if s.Language == "" {
		s.Language = "system"
	}
	if s.Language != "system" && s.Language != "zh-CN" && s.Language != "zh-TW" && s.Language != "en" {
		return Settings{}, errors.New("Invalid language.")
	}
	return s, nil
}

func (s Settings) Locale() string {
	if s.Language == "" || s.Language == "system" {
		return os.Getenv("YOBO_SYSTEM_LANGUAGE")
	}
	return s.Language
}

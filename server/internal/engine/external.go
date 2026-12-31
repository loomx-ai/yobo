package engine

import (
	"embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

//go:embed agents
var agentProfiles embed.FS

type externalACP struct {
	ID, Name, Binary, NPMPackage, BinDir string
	AskMode                              string
	Args, Aliases, Env                   []string
}

var externalAgents = map[string]externalACP{}

func init() {
	files, err := agentProfiles.ReadDir("agents")
	if err != nil {
		panic(err)
	}
	for _, file := range files {
		if filepath.Ext(file.Name()) != ".json" {
			continue
		}
		data, err := agentProfiles.ReadFile("agents/" + file.Name())
		if err != nil {
			panic(err)
		}
		var profile externalACP
		if err := json.Unmarshal(data, &profile); err != nil {
			panic(err)
		}
		if profile.ID == "" || profile.ID+".json" != file.Name() || Supported(profile.ID) || profile.Binary == "" || profile.Name == "" {
			panic(fmt.Sprintf("Invalid external agent profile %s", file.Name()))
		}
		externalAgents[profile.ID] = profile
		executables[profile.ID] = profile.Binary
		engines = append(engines, profile.ID)
	}
}

func ExternalSetup(name string) string {
	if _, exists := externalAgents[name]; exists {
		return "Open Settings → Agent to finish setup."
	}
	return ""
}

func (profile externalACP) executable(searchPath string) string {
	if profile.BinDir != "" {
		if home, err := os.UserHomeDir(); err == nil {
			searchPath += string(os.PathListSeparator) + filepath.Join(home, profile.BinDir)
		}
	}
	dirs := filepath.SplitList(searchPath)
	absolute := dirs[:0]
	for _, dir := range dirs {
		if filepath.IsAbs(dir) {
			absolute = append(absolute, dir)
		}
	}
	searchPath = strings.Join(absolute, string(os.PathListSeparator))
	for _, binary := range append([]string{profile.Binary}, profile.Aliases...) {
		if path := lookupInPath(binary, searchPath); path != "" {
			return path
		}
	}
	return ""
}

func modelConfig(created object) object {
	for _, value := range array(created, "configOptions") {
		option, _ := value.(object)
		if str(option, "category") == "model" || str(option, "id") == "model" {
			return option
		}
	}
	return nil
}

func externalModels(created object) []ModelOption {
	options := []ModelOption{}
	seen := map[string]bool{}
	add := func(id, label, current string) {
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		if label == "" {
			label = id
		}
		options = append(options, ModelOption{ID: id, Label: label, IsDefault: id == current})
	}
	config := modelConfig(created)
	for _, value := range array(config, "options") {
		row, _ := value.(object)
		add(str(row, "value"), str(row, "name"), str(config, "currentValue"))
		for _, grouped := range array(row, "options") {
			choice, _ := grouped.(object)
			add(str(choice, "value"), str(choice, "name"), str(config, "currentValue"))
		}
	}
	if len(options) == 0 {
		models := obj(created, "models")
		for _, value := range array(models, "availableModels") {
			row, _ := value.(object)
			add(str(row, "modelId"), str(row, "name"), str(models, "currentModelId"))
		}
	}
	return options
}

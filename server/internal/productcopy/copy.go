package productcopy

import (
	_ "embed"
	"encoding/json"
	"strings"
)

//go:embed ui-copy.json
var uiCopyData []byte

var uiTranslations = func() map[string]map[string]string {
	var entries map[string]map[string]string
	if err := json.Unmarshal(uiCopyData, &entries); err != nil {
		panic(err)
	}
	return entries
}()

func Locale(language string) string {
	language = strings.ToLower(strings.TrimSpace(language))
	if language != "zh" && !strings.HasPrefix(language, "zh-") {
		return "en"
	}
	locale := "zh-CN"
	for _, tag := range strings.Split(language, "-")[1:] {
		switch tag {
		case "hant", "tw", "hk", "mo":
			locale = "zh-TW"
		}
	}
	return locale
}

func Text(language, english string) string {
	if translated := uiTranslations[english][Locale(language)]; translated != "" {
		return translated
	}
	return english
}

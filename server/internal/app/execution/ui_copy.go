package execution

import (
	"yobo/server/internal/productcopy"
	"yobo/server/internal/settings"
)

func uiLanguage(settings settings.Settings) string {
	return settings.Locale()
}

func uiCopy(language, english string) string {
	return productcopy.Text(language, english)
}

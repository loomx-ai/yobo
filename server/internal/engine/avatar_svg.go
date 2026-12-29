package engine

import (
	"bytes"
	"encoding/xml"
	"io"
	"regexp"
	"strings"
)

var avatarElement = regexp.MustCompile(`^(svg|g|path|circle|ellipse|rect|polygon|polyline|line|defs|linearGradient|radialGradient|stop|clipPath|title|desc)$`)
var avatarAttribute = regexp.MustCompile(`^(id|version|width|height|viewBox|preserveAspectRatio|transform|d|points|[xy][12]?|c[xy]|r[xy]?|f[xy]|opacity|fill|fill-rule|fill-opacity|clip-path|clip-rule|stroke|stroke-(width|opacity|dasharray|dashoffset|linecap|linejoin|miterlimit)|offset|gradientUnits|gradientTransform|stop-color|stop-opacity|spreadMethod|vector-effect)$`)
var localPaint = regexp.MustCompile(`^(#[0-9a-fA-F]{3,8}|[A-Za-z]+|rgba?\([0-9.,% ]+\)|url\(#[a-zA-Z_][a-zA-Z0-9_.-]*\))$`)
var avatarMetadata = regexp.MustCompile(`^(role|aria-[a-z-]+|data-[a-z-]+|class|shape-rendering|color-interpolation|enable-background|filter)$`)

// SVG is a transient image source, never markup in the renderer or persisted Bot data.
func avatarSVG(reply string) ([]byte, error) {
	start, end := strings.Index(reply, "<svg"), strings.LastIndex(reply, "</svg>")
	if start < 0 || end <= start || end-start > 96<<10 {
		return nil, errNoAvatar
	}
	raw := reply[start : end+6]
	d := xml.NewDecoder(strings.NewReader(raw))
	var image bytes.Buffer
	out := xml.NewEncoder(&image)
	depth, count := 0, 0
	for {
		token, err := d.Token()
		if err == io.EOF && depth == 0 && count > 1 {
			if out.Close() != nil {
				return nil, errNoAvatar
			}
			return image.Bytes(), nil
		}
		if err != nil {
			return nil, errNoAvatar
		}
		switch v := token.(type) {
		case xml.StartElement:
			// Some generators include editor metadata or optional shadow effects.
			// Omit the entire subtree and never retain filter references.
			if depth > 0 && (v.Name.Local == "metadata" || v.Name.Local == "filter") {
				if d.Skip() != nil {
					return nil, errNoAvatar
				}
				continue
			}
			depth++
			count++
			if count > 1200 || depth > 32 || !avatarElement.MatchString(v.Name.Local) ||
				(depth == 1) != (v.Name.Local == "svg") || depth == 1 && count != 1 || v.Name.Space != "" && v.Name.Space != "http://www.w3.org/2000/svg" {
				return nil, errNoAvatar
			}
			element := xml.StartElement{Name: xml.Name{Local: v.Name.Local}}
			if depth == 1 {
				for _, pair := range [][2]string{{"xmlns", "http://www.w3.org/2000/svg"}, {"width", "512"}, {"height", "512"}} {
					element.Attr = append(element.Attr, xml.Attr{Name: xml.Name{Local: pair[0]}, Value: pair[1]})
				}
			}
			for _, attr := range v.Attr {
				key := attr.Name.Local
				if attr.Name.Space == "xmlns" || avatarMetadata.MatchString(key) {
					continue
				}
				if key == "xmlns" && attr.Name.Space == "" && attr.Value == "http://www.w3.org/2000/svg" {
					continue
				}
				if attr.Name.Space != "" || !avatarAttribute.MatchString(key) {
					return nil, errNoAvatar
				}
				if depth == 1 && (key == "width" || key == "height") {
					continue
				}
				element.Attr = append(element.Attr, attr)
				switch key {
				case "fill", "stroke", "stop-color", "clip-path":
					if !localPaint.MatchString(strings.TrimSpace(attr.Value)) {
						return nil, errNoAvatar
					}
				}
			}
			token = element
		case xml.EndElement:
			token = xml.EndElement{Name: xml.Name{Local: v.Name.Local}}
			depth--
		case xml.CharData:
		case xml.Comment:
			continue
		default:
			return nil, errNoAvatar
		}
		if out.EncodeToken(token) != nil {
			return nil, errNoAvatar
		}
	}
}

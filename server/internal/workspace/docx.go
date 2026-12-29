package workspace

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"strings"
)

func DocxText(data []byte) (string, error) {
	reader, e := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if e != nil {
		return "", e
	}
	for _, file := range reader.File {
		if file.Name != "word/document.xml" {
			continue
		}
		if file.UncompressedSize64 > 4<<20 {
			return "", errors.New("The document text is too large.")
		}
		stream, e := file.Open()
		if e != nil {
			return "", e
		}
		defer stream.Close()
		decoder := xml.NewDecoder(io.LimitReader(stream, 4<<20))
		var out strings.Builder
		inText := false
		for {
			token, e := decoder.Token()
			if e == io.EOF {
				break
			}
			if e != nil {
				return "", e
			}
			switch t := token.(type) {
			case xml.StartElement:
				inText = t.Name.Local == "t"
			case xml.EndElement:
				if t.Name.Local == "p" {
					out.WriteByte('\n')
				}
				inText = false
			case xml.CharData:
				if inText {
					out.Write(t)
				}
			}
			if out.Len() > 128<<10 {
				return "", errors.New("The document text exceeds 128 KiB. Split it into smaller files.")
			}
		}
		return out.String(), nil
	}
	return "", errors.New("The file is not a valid Word document.")
}

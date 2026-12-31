package qqbot

import (
	"encoding/xml"
	"strings"
	"testing"
)

func TestGenerateQRSVGProducesValidOfflineSVG(t *testing.T) {
	svg, err := GenerateQRSVG("https://q.qq.com/qqbot/openclaw/connect.html?task_id=abc&source=notify-hub&_wv=2")
	if err != nil {
		t.Fatalf("GenerateQRSVG() error = %v", err)
	}
	var parsed struct {
		XMLName xml.Name
	}
	if err := xml.Unmarshal(svg, &parsed); err != nil {
		t.Fatalf("QR SVG is not valid XML: %v (%s)", err, svg)
	}
	if parsed.XMLName.Local != "svg" {
		t.Fatalf("root element = %q, want svg", parsed.XMLName.Local)
	}
	text := string(svg)
	for _, want := range []string{`xmlns="http://www.w3.org/2000/svg"`, "viewBox=", "<path", "<rect"} {
		if !strings.Contains(text, want) {
			t.Fatalf("QR SVG missing %q: %s", want, text)
		}
	}
	if strings.Contains(strings.ToLower(text), "<script") {
		t.Fatalf("QR SVG contains script: %s", text)
	}
}

func TestGenerateQRSVGRejectsEmptyText(t *testing.T) {
	if _, err := GenerateQRSVG(""); err == nil {
		t.Fatal("GenerateQRSVG(empty) error = nil")
	}
}

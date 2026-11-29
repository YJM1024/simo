package chat

import (
	"context"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func svgCanvas(source string) (int, int, error) {
	var root struct {
		XMLName xml.Name `xml:"svg"`
		Width   string   `xml:"width,attr"`
		Height  string   `xml:"height,attr"`
		ViewBox string   `xml:"viewBox,attr"`
	}
	decoder := xml.NewDecoder(strings.NewReader(source))
	if err := decoder.Decode(&root); err != nil {
		return 0, 0, err
	}
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return 0, 0, err
		}
		switch t := token.(type) {
		case xml.Comment, xml.ProcInst:
			continue
		case xml.CharData:
			if strings.TrimSpace(string(t)) == "" {
				continue
			}
		}
		return 0, 0, fmt.Errorf("SVG 根元素之后有无效内容")
	}
	if root.XMLName.Space != "http://www.w3.org/2000/svg" {
		return 0, 0, fmt.Errorf("缺少 SVG 命名空间")
	}
	// Unspecified or percentage dimensions use the intrinsic viewBox, or the
	// default SVG viewport when the source has no intrinsic aspect ratio.
	vw, vh := 300.0, 150.0
	if root.ViewBox != "" {
		fields := strings.Fields(strings.ReplaceAll(root.ViewBox, ",", " "))
		if len(fields) != 4 {
			return 0, 0, fmt.Errorf("viewBox 应有 4 个数")
		}
		var values [4]float64
		for i, field := range fields {
			n, err := strconv.ParseFloat(field, 64)
			if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
				return 0, 0, fmt.Errorf("viewBox 数值无效")
			}
			values[i] = n
		}
		vw, vh = values[2], values[3]
		if vw <= 0 || vh <= 0 {
			return 0, 0, fmt.Errorf("viewBox 宽高必须大于 0")
		}
	}
	width, err := svgPixels(root.Width)
	if err != nil {
		return 0, 0, err
	}
	height, err := svgPixels(root.Height)
	if err != nil {
		return 0, 0, err
	}
	switch {
	case width == 0 && height == 0:
		width, height = vw, vh
	case width == 0:
		width = height * vw / vh
	case height == 0:
		height = width * vh / vw
	}
	// Pillow's normal decompression warning limit also bounds browser allocation.
	if width > 32767 || height > 32767 || math.Ceil(width)*math.Ceil(height) > 89478485 {
		return 0, 0, fmt.Errorf("SVG 画布过大")
	}
	return int(math.Ceil(width)), int(math.Ceil(height)), nil
}

func svgPixels(raw string) (float64, error) {
	value := strings.TrimSpace(raw)
	if value == "" || value == "auto" {
		return 0, nil
	}
	i := len(value)
	for i > 0 && (value[i-1] >= 'a' && value[i-1] <= 'z' || value[i-1] == '%') {
		i--
	}
	n, err := strconv.ParseFloat(value[:i], 64)
	if err != nil || n <= 0 || math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, fmt.Errorf("SVG 尺寸无效: %s", raw)
	}
	factor, ok := map[string]float64{"": 1, "px": 1, "in": 96, "cm": 96 / 2.54, "mm": 96 / 25.4, "pt": 96.0 / 72, "pc": 16, "%": 0}[value[i:]]
	if !ok {
		return 0, fmt.Errorf("未知 SVG 长度单位: %s", value[i:])
	}
	return n * factor, nil
}

func (m *Module) renderSVG(ctx context.Context, chrome, dir, source string) (string, error) {
	width, height, err := svgCanvas(source)
	if err != nil {
		return "", err
	}
	// An SVG in an img is a static image document. It has no access to the
	// enclosing page or filesystem. Only the embedded data URL is allowed.
	encoded := base64.StdEncoding.EncodeToString([]byte(source))
	doc := fmt.Sprintf(`<!doctype html><meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src data:; style-src 'unsafe-inline'"><style>html,body{margin:0;background:transparent}img{display:block}</style><img width="%d" height="%d" src="data:image/svg+xml;base64,%s">`, width, height, encoded)
	htmlPath := filepath.Join(dir, "image.html")
	if err := os.WriteFile(htmlPath, []byte(doc), 0o600); err != nil {
		return "", err
	}
	out := filepath.Join(dir, "raster.png")
	err = m.renderGeneratedHTML(ctx, chrome, dir, htmlPath, "--hide-scrollbars", "--default-background-color=00000000", "--force-device-scale-factor=1", fmt.Sprintf("--window-size=%d,%d", width, height), "--screenshot="+out)
	return out, err
}

package ai

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRenderMarkdownPDFWithMath(t *testing.T) {
	dir := filepath.Join("..", "..", "ai-math")
	if _, err := os.Stat(filepath.Join(dir, "node_modules", "mathjax-full")); err != nil {
		t.Skip("mathjax not installed")
	}
	for _, binary := range []string{"node", "weasyprint"} {
		if _, err := exec.LookPath(binary); err != nil {
			t.Skipf("%s not installed", binary)
		}
	}
	pdf, err := RenderMarkdownPDF(context.Background(), "### 第 1 题\n\n**答案：** $\\frac{1}{3}$\n\n$$A^{-1}=\\frac{1}{ad-bc}\\begin{bmatrix}d&-b\\\\-c&a\\end{bmatrix}$$", dir)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(pdf, []byte("%PDF")) {
		t.Fatalf("not a PDF (%d bytes)", len(pdf))
	}
	// MathJax SVG is drawn as paths, so the raw LaTeX must be gone.
	if _, err := exec.LookPath("pdftotext"); err == nil {
		cmd := exec.Command("pdftotext", "-", "-")
		cmd.Stdin = bytes.NewReader(pdf)
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		for _, raw := range []string{"frac", "bmatrix", "A^{-1}"} {
			if strings.Contains(string(out), raw) {
				t.Fatalf("raw LaTeX %q still in PDF text: %s", raw, out)
			}
		}
	}
}

package router

import (
	"net/url"
	"strings"
	"testing"
)

const sampleSPAIndexHTML = `<!doctype html>
<html lang="en">
<head>
  <meta charset="UTF-8" />
  <link rel="canonical" href="https://apivel.com/" />
  <title>DeepSeek API Pricing: PayPal & OpenAI Gateway | APIVEL</title>
  <meta name="title" content="DeepSeek API Pricing: PayPal & OpenAI Gateway | APIVEL" />
  <meta
    name="description"
    content="Compare DeepSeek API pricing & token rates."
  />
  <meta name="robots" content="index, follow, max-image-preview:large, max-snippet:-1, max-video-preview:-1" />
  <meta property="og:url" content="https://apivel.com/" />
  <meta property="og:title" content="DeepSeek API Pricing: PayPal & OpenAI Gateway | APIVEL" />
  <meta property="og:description" content="Compare DeepSeek API pricing & token rates." />
  <meta name="twitter:url" content="https://apivel.com/" />
  <meta name="twitter:title" content="DeepSeek API Pricing: PayPal & OpenAI Gateway | APIVEL" />
  <meta name="twitter:description" content="Compare DeepSeek API pricing & token rates." />
</head>
<body><div id="root"></div></body>
</html>`

func TestApplyRouteSEOToHTML_PricingCanonicalAndMeta(t *testing.T) {
	out, noIndexRobots := applyRouteSEOToHTML([]byte(sampleSPAIndexHTML), "/pricing", url.Values{"tab": {"models"}})
	if noIndexRobots != "" {
		t.Fatalf("expected /pricing to be indexable, got %q", noIndexRobots)
	}
	html := string(out)
	if !strings.Contains(html, `<link rel="canonical" href="https://apivel.com/pricing" />`) {
		t.Fatalf("expected /pricing canonical tag, got:\n%s", html)
	}
	if !strings.Contains(html, `<meta property="og:url" content="https://apivel.com/pricing" />`) {
		t.Fatalf("expected /pricing og:url tag")
	}
	if !strings.Contains(html, `<meta name="twitter:url" content="https://apivel.com/pricing" />`) {
		t.Fatalf("expected /pricing twitter:url tag")
	}
	if !strings.Contains(html, `<title>Plans &amp; Model Pricing Directory (DeepSeek, Qwen, GLM, Kimi) | APIVEL</title>`) {
		t.Fatalf("expected /pricing custom title, got:\n%s", html)
	}
}

func TestApplyRouteSEOToHTML_PricingModelDetail(t *testing.T) {
	out, noIndexRobots := applyRouteSEOToHTML([]byte(sampleSPAIndexHTML), "/pricing/deepseek-v4-flash/", nil)
	if noIndexRobots != "" {
		t.Fatalf("expected /pricing/deepseek-v4-flash to be indexable, got %q", noIndexRobots)
	}
	html := string(out)
	if !strings.Contains(html, `<link rel="canonical" href="https://apivel.com/pricing/deepseek-v4-flash" />`) {
		t.Fatalf("expected model pricing canonical tag, got:\n%s", html)
	}
	if !strings.Contains(html, `<title>deepseek-v4-flash API Pricing &amp; Token Rates | APIVEL</title>`) {
		t.Fatalf("expected model pricing title, got:\n%s", html)
	}
}

func TestApplyRouteSEOToHTML_SignUpRedirectNoIndex(t *testing.T) {
	q := url.Values{"redirect": {"/playground?model=qwen3.8-flash"}}
	out, noIndexRobots := applyRouteSEOToHTML([]byte(sampleSPAIndexHTML), "/sign-up", q)
	if noIndexRobots != "noindex, nofollow" {
		t.Fatalf("expected /sign-up?redirect=... to be noindex, nofollow, got %q", noIndexRobots)
	}
	html := string(out)
	if !strings.Contains(html, `<meta name="robots" content="noindex, nofollow" />`) {
		t.Fatalf("expected noindex meta tag, got:\n%s", html)
	}
	if strings.Contains(html, `rel="canonical"`) {
		t.Fatalf("expected canonical tag to be omitted on noindex redirect page, got:\n%s", html)
	}
	// Verify literal $0.20 in sign-up description was not corrupted by regex $ expansion.
	if !strings.Contains(html, `$0.20`) {
		t.Fatalf("expected $0.20 in sign-up meta to be preserved literally, got:\n%s", html)
	}
}

func TestApplyRouteSEOToHTML_CleanSignUpGetsOwnCanonical(t *testing.T) {
	out, noIndexRobots := applyRouteSEOToHTML([]byte(sampleSPAIndexHTML), "/sign-up", nil)
	if noIndexRobots != "" {
		t.Fatalf("expected clean /sign-up without ?redirect= to remain indexable, got %q", noIndexRobots)
	}
	html := string(out)
	if !strings.Contains(html, `<link rel="canonical" href="https://apivel.com/sign-up" />`) {
		t.Fatalf("expected /sign-up canonical tag, got:\n%s", html)
	}
	if !strings.Contains(html, `content="index, follow`) {
		t.Fatalf("expected index, follow robots tag on clean /sign-up")
	}
}

func TestApplyRouteSEOToHTML_InternalPlaygroundNoIndex(t *testing.T) {
	out, noIndexRobots := applyRouteSEOToHTML([]byte(sampleSPAIndexHTML), "/playground", url.Values{"model": {"qwen3.8-flash"}})
	if noIndexRobots != "noindex, nofollow" {
		t.Fatalf("expected /playground to be noindex, nofollow, got %q", noIndexRobots)
	}
	html := string(out)
	if !strings.Contains(html, `<meta name="robots" content="noindex, nofollow" />`) {
		t.Fatalf("expected noindex meta tag for /playground")
	}
}

func TestApplyRouteSEOToHTML_ForgotPasswordAndRefundNoIndexFollow(t *testing.T) {
	for _, path := range []string{"/forgot-password", "/refund"} {
		out, noIndexRobots := applyRouteSEOToHTML([]byte(sampleSPAIndexHTML), path, nil)
		if noIndexRobots != "noindex, follow" {
			t.Fatalf("expected %s to be noindex, follow, got %q", path, noIndexRobots)
		}
		html := string(out)
		if !strings.Contains(html, `<meta name="robots" content="noindex, follow" />`) {
			t.Fatalf("expected noindex, follow meta tag for %s, got:\n%s", path, html)
		}
		if strings.Contains(html, `rel="canonical"`) {
			t.Fatalf("expected canonical tag to be omitted on %s, got:\n%s", path, html)
		}
	}
}


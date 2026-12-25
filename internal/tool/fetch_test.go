package tool

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"
)

// fetchTestServer runs a local httptest server and lifts the private-address
// refusal for the test process; the refusal itself is asserted separately.
func fetchTestServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	t.Setenv("PAI_FETCH_ALLOW_PRIVATE", "1")
	return server
}

func TestFetchPageExtractsArticle(t *testing.T) {
	server := fetchTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("User-Agent") == "" {
			t.Errorf("request = %s %q", r.Method, r.Header.Get("User-Agent"))
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(`<!doctype html><html><head>
			<title>Test Page</title>
			<meta name="author" content="Ada Lovelace">
			</head><body><nav>skip navigation</nav>
			<article><h1>Heading</h1><p>This is the first paragraph of a reasonably long test article about the fetch tool and how it extracts readable text from a web page. It needs enough text for readability to accept the article node rather than falling back to the whole document.</p><p>This is the second paragraph, which adds a little more content so that the extraction heuristic treats this block as a genuine article body with several sentences and useful facts.</p></article>
			<footer>footer text</footer></body></html>`))
	})

	res, err := FetchPage(context.Background(), FetchRequest{URL: server.URL + "/page"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Title != "Test Page" || res.Author != "Ada Lovelace" {
		t.Fatalf("title/author = %q / %q", res.Title, res.Author)
	}
	if !strings.Contains(res.Body, "first paragraph") {
		t.Fatalf("body = %q", res.Body)
	}
	if strings.Contains(res.Body, "skip navigation") {
		t.Errorf("navigation leaked into the article: %q", res.Body)
	}
	formatted := res.Format()
	for _, want := range []string{"URL: " + server.URL + "/page", "TITLE: Test Page", "AUTHOR: Ada Lovelace", "UNTRUSTED EXTERNAL CONTENT"} {
		if !strings.Contains(formatted, want) {
			t.Errorf("format lacks %q:\n%s", want, formatted)
		}
	}
}

func TestFetchPageRefusesPrivateAddresses(t *testing.T) {
	t.Setenv("PAI_FETCH_ALLOW_PRIVATE", "")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("a private address must not be contacted")
		w.Write([]byte("secret"))
	}))
	defer server.Close()
	for _, raw := range []string{server.URL, "http://127.0.0.1:1/", "http://localhost:8080/", "http://[::1]:80/"} {
		if _, err := FetchPage(context.Background(), FetchRequest{URL: raw}); err == nil || !strings.Contains(err.Error(), "private address") {
			t.Errorf("%s: err = %v, want private-address refusal", raw, err)
		}
	}
}

func TestFetchPageRefusesUnsupportedAndCredentials(t *testing.T) {
	t.Setenv("PAI_FETCH_ALLOW_PRIVATE", "1")
	for raw, want := range map[string]string{
		"ftp://example.com/x":            "only http(s)",
		"https://user:pass@example.com/": "credentials",
		"https://":                       "no host",
	} {
		if _, err := FetchPage(context.Background(), FetchRequest{URL: raw}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", raw, err, want)
		}
	}
}

func TestFetchPageErrorsAndRedirects(t *testing.T) {
	server := fetchTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/pdf":
			w.Header().Set("Content-Type", "application/pdf")
			w.Write([]byte("%PDF"))
		case "/missing":
			http.Error(w, "nope", http.StatusNotFound)
		case "/empty":
			w.Header().Set("Content-Type", "text/html")
			w.Write([]byte(`<html><body><script>only()</script></body></html>`))
		case "/plain":
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Write([]byte("plain text body"))
		case "/redirect-ftp":
			http.Redirect(w, r, "ftp://example.com/file", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	})
	ctx := context.Background()
	if _, err := FetchPage(ctx, FetchRequest{URL: server.URL + "/pdf"}); err == nil || !strings.Contains(err.Error(), "PDF is not supported") {
		t.Errorf("pdf: %v", err)
	}
	if _, err := FetchPage(ctx, FetchRequest{URL: server.URL + "/missing"}); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("404: %v", err)
	}
	if _, err := FetchPage(ctx, FetchRequest{URL: server.URL + "/empty"}); err == nil {
		t.Error("empty body should fail")
	}
	res, err := FetchPage(ctx, FetchRequest{URL: server.URL + "/plain"})
	if err != nil || res.Body != "plain text body" {
		t.Fatalf("plain = %+v, %v", res, err)
	}
	// Every redirect hop is re-validated: a hop to a non-http(s) scheme is refused
	// before it is followed, even under the private-address test override.
	if _, err := FetchPage(ctx, FetchRequest{URL: server.URL + "/redirect-ftp"}); err == nil || !strings.Contains(err.Error(), "only http(s)") {
		t.Errorf("redirect to ftp: %v", err)
	}
}

func TestFetchPageCapsBodyAndHonorsCharset(t *testing.T) {
	gbk, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte("<html><body><main>" + strings.Repeat("中", 50) + "</main></body></html>"))
	if err != nil {
		t.Fatal(err)
	}
	server := fetchTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=gbk")
		w.Write(gbk)
	})
	res, err := FetchPage(context.Background(), FetchRequest{URL: server.URL, MaxChars: 20})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Body, "中") {
		t.Errorf("GBK was not decoded: %q", res.Body)
	}
	if !strings.Contains(res.Body, "truncated to 20 characters") {
		t.Errorf("capped body = %q", res.Body)
	}
}

func TestFetchPageIgnoresURLAuthor(t *testing.T) {
	server := fetchTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte(`<html><head><meta property="article:author" content="https://social.example/@someone"></head><body><main><p>Some content with enough words for an article body, repeated a couple of times so the extractor keeps it.</p></main></body></html>`))
	})
	res, err := FetchPage(context.Background(), FetchRequest{URL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	if res.Author != "" {
		t.Errorf("a profile URL must not be reported as an author: %q", res.Author)
	}
}

func TestDecodeFetchRequest(t *testing.T) {
	for in, want := range map[string]string{
		`"https://example.com"`:                             "https://example.com",
		`{"url":" https://example.com/a ","max_chars":100}`: "https://example.com/a",
	} {
		req, err := DecodeFetchRequest([]byte(in))
		if err != nil || req.URL != want {
			t.Errorf("%s => %+v, %v", in, req, err)
		}
	}
	if req, _ := DecodeFetchRequest([]byte(`{"url":"https://example.com"}`)); req.MaxChars != fetchDefaultMaxChars {
		t.Errorf("default max_chars = %d", req.MaxChars)
	}
	if req, _ := DecodeFetchRequest([]byte(`{"url":"https://example.com","max_chars":10}`)); req.MaxChars != fetchMinChars {
		t.Errorf("clamped max_chars = %d", req.MaxChars)
	}
	if _, err := DecodeFetchRequest([]byte(`{"max_chars":10}`)); err == nil {
		t.Error("missing url accepted")
	}
}

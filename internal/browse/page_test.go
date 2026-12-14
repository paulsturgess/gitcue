package browse

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/input"
	cdpruntime "github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
)

// TestPage drives the page in headless Chrome, one subtest per feature, each
// in its own tab of one browser. It finds Chrome through GITCUE_TEST_CHROME
// or the usual install paths, and skips without one, except in CI.
func TestPage(t *testing.T) {
	if testing.Short() {
		t.Skip("browser tests don't run with -short")
	}
	opts := append(chromedp.DefaultExecAllocatorOptions[:], chromedp.WindowSize(1300, 800))
	switch path := chromePath(); {
	case path != "":
		opts = append(opts, chromedp.ExecPath(path))
	case os.Getenv("CI") != "":
		t.Fatal("no Chrome to run the browser tests: install Chrome or set GITCUE_TEST_CHROME")
	default:
		t.Skip("no Chrome found: set GITCUE_TEST_CHROME to run the browser tests")
	}
	// GitHub's Ubuntu runners block the user namespaces Chrome's sandbox
	// needs. The browser only loads the test's own pages, on a throwaway VM.
	if os.Getenv("CI") != "" && runtime.GOOS == "linux" {
		opts = append(opts, chromedp.NoSandbox)
	}

	srv := httptest.NewServer(newServer(t, true))
	t.Cleanup(srv.Close)
	allocCtx, cancel := chromedp.NewExecAllocator(context.Background(), opts...)
	t.Cleanup(cancel)
	browserCtx, cancel := chromedp.NewContext(allocCtx)
	t.Cleanup(cancel)
	// The first run starts the browser, which lives as long as browserCtx.
	if err := chromedp.Do(browserCtx); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		run  func(p *page)
	}{
		{"token", testAccessToken},
		{"repo list", testRepoList},
		{"switching repos", testSwitchingRepos},
		{"tree", testTree},
		{"blame", testBlame},
		{"line ranges and copying", testLinesAndCopying},
		{"occurrences and wrap", testOccurrencesAndWrap},
		{"changes", testChanges},
		{"history", testHistory},
		{"markdown", testMarkdownPage},
		{"finder", testFinder},
		{"search", testSearchPage},
		{"sidebar", testSidebar},
		{"refresh on return", testRefreshOnReturn},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.run(newPage(t, browserCtx, srv.URL))
		})
	}
}

// chromePath finds Chrome: GITCUE_TEST_CHROME, then a full Chrome or
// Chromium, which behave as the browser people use, unlike headless_shell.
func chromePath() string {
	if p := os.Getenv("GITCUE_TEST_CHROME"); p != "" {
		return p
	}
	for _, p := range []string{
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"/Applications/Chromium.app/Contents/MacOS/Chromium",
		"chromium", "chromium-browser", "google-chrome", "google-chrome-stable",
	} {
		if found, err := exec.LookPath(p); err == nil {
			return found
		}
	}
	return ""
}

// page is one tab, with helpers that fail the test on error. It fails the
// test too when the page throws.
type page struct {
	t    *testing.T
	ctx  context.Context
	base string
}

func newPage(t *testing.T, browserCtx context.Context, base string) *page {
	ctx, cancel := chromedp.NewContext(browserCtx)
	t.Cleanup(cancel)
	var mu sync.Mutex
	var thrown []string
	if err := chromedp.Listen(ctx, func(ev any) {
		if e, ok := ev.(*cdpruntime.EventExceptionThrown); ok {
			mu.Lock()
			d := e.ExceptionDetails
			msg := d.Text
			if d.Exception != nil && d.Exception.Description != "" {
				msg = d.Exception.Description
			}
			thrown = append(thrown, fmt.Sprintf("%s (%s:%d)", msg, d.URL, d.LineNumber+1))
			mu.Unlock()
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		mu.Lock()
		defer mu.Unlock()
		for _, e := range thrown {
			t.Errorf("the page threw: %s", e)
		}
	})
	p := &page{t: t, ctx: ctx, base: base}
	// Each tab takes the token as gitcue browse hands it over, so a subtest
	// can run on its own.
	p.do(chromedp.Navigate(base + "/#token=" + testToken))
	p.wait(`location.hash === ""`)
	return p
}

func (p *page) do(actions ...chromedp.Action[chromedp.Void]) {
	p.t.Helper()
	ctx, cancel := context.WithTimeout(p.ctx, 10*time.Second)
	defer cancel()
	if err := chromedp.Do(ctx, actions...); err != nil {
		p.t.Fatal(err)
	}
}

// open loads a page from the server. A stub records what the page copies.
func (p *page) open(path string) {
	p.t.Helper()
	p.do(chromedp.Navigate(p.base + path))
	p.js(`navigator.clipboard.writeText = (text) => { window.copied = text; return Promise.resolve(); }`)
}

// js runs an expression and returns its value as a string.
func (p *page) js(expr string) string {
	p.t.Helper()
	ctx, cancel := context.WithTimeout(p.ctx, 10*time.Second)
	defer cancel()
	v, err := chromedp.Run(ctx, chromedp.Evaluate[any](expr))
	if err != nil {
		p.t.Fatalf("%s: %v", expr, err)
	}
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

// wait waits until a JavaScript expression is truthy.
func (p *page) wait(expr string) {
	p.t.Helper()
	ctx, cancel := context.WithTimeout(p.ctx, 5*time.Second)
	defer cancel()
	if _, err := chromedp.Run(ctx, chromedp.Poll[chromedp.Void](expr)); err != nil {
		p.t.Fatalf("waiting for %s: %v\n%s", expr, err, p.state())
	}
}

// state describes what the page shows, for a test that fails in CI, where
// there's no browser to look at.
func (p *page) state() string {
	ctx, cancel := context.WithTimeout(p.ctx, 5*time.Second)
	defer cancel()
	v, err := chromedp.Run(ctx, chromedp.Evaluate[string](`JSON.stringify({
		url: location.href,
		title: document.title,
		focused: document.activeElement?.outerHTML.slice(0, 120),
		popovers: [...document.querySelectorAll(":popover-open")].map((e) => e.id),
		content: document.querySelector("#content")?.innerText.slice(0, 400),
	}, null, 1)`))
	if err != nil {
		return "the page's state is unknown: " + err.Error()
	}
	return "the page: " + v
}

func (p *page) waitFor(css string) {
	p.t.Helper()
	p.wait(fmt.Sprintf("document.querySelector(%q)", css))
}

func (p *page) click(css string) {
	p.t.Helper()
	p.do(chromedp.Click(chromedp.CSS(css)))
}

// center returns the middle of the first element css matches, in the
// window's coordinates.
func (p *page) center(css string) (x, y float64) {
	p.t.Helper()
	p.waitFor(css)
	p.js(fmt.Sprintf("document.querySelector(%q).scrollIntoView({block: 'nearest', inline: 'nearest'})", css))
	if _, err := fmt.Sscan(p.js(fmt.Sprintf("(r => `${r.x + r.width / 2} ${r.y + r.height / 2}`)(document.querySelector(%q).getBoundingClientRect())", css)), &x, &y); err != nil {
		p.t.Fatal(err)
	}
	return x, y
}

func (p *page) hover(css string) {
	p.t.Helper()
	x, y := p.center(css)
	p.do(chromedp.MouseEvent(input.DispatchMouseEventTypeMouseMoved, x, y))
}

func (p *page) clickWith(css string, opts ...chromedp.MouseOption) {
	p.t.Helper()
	x, y := p.center(css)
	p.do(chromedp.MouseClickXY(x, y, opts...))
}

func (p *page) typeKeys(css, text string) {
	p.t.Helper()
	p.do(chromedp.Focus(chromedp.CSS(css)), chromedp.KeyEvent(text))
}

func (p *page) expect(expr, want string) {
	p.t.Helper()
	if got := p.js(expr); got != want {
		p.t.Errorf("%s = %q, want %q", expr, got, want)
	}
}

func (p *page) expectContains(expr, want string) {
	p.t.Helper()
	if got := p.js(expr); !strings.Contains(got, want) {
		p.t.Errorf("%s = %q, want it to contain %q", expr, got, want)
	}
}

const pathAndQuery = "location.pathname + location.search + location.hash"

func testAccessToken(p *page) {
	p.js(`localStorage.clear()`)
	p.open("/")
	p.waitFor(".token-help")
	p.expectContains(`document.querySelector(".command code").textContent`, "gitcue browse --url")

	p.open("/#token=" + testToken)
	p.waitFor(".repo-card")
	p.expect("location.hash", "")
	p.expect(`localStorage.getItem("gitcue-browse-token")`, testToken)
	p.expect("document.cookie", "")
}

func testRepoList(p *page) {
	p.open("/")
	p.waitFor(".repo-card")
	p.expect(`document.querySelector(".home-head .meta").textContent`, "2 repos · 1 worktree")
	p.expectContains(`document.querySelector(".tree-link.main .subject").textContent`, "say goodbye (#34)")
	p.wait(`document.querySelector("a[data-repo=alpha] .uncommitted")`)
	p.expect(`[...document.querySelectorAll(".uncommitted")].map(u => u.closest("a").dataset.repo + ": " + u.textContent).join()`, "alpha: 4 uncommitted,worktrees/alpha/feature: 1 uncommitted")
	p.typeKeys(".repo-filter", "beta")
	p.expect(`[...document.querySelectorAll(".repo-card")].filter(c => !c.hidden).length`, "1")
	p.do(chromedp.KeyEvent("\r"))
	p.wait(`location.pathname === "/beta/-/"`)
}

// testSwitchingRepos opens alpha, whose files arrive late, then beta before
// they do: the tree must show beta's files, not alpha's.
func testSwitchingRepos(p *page) {
	p.open("/")
	p.waitFor(".repo-card")
	p.js(`(() => {
		const fetchNow = window.fetch;
		window.fetch = (url, opts) => String(url).includes("files?repo=alpha")
			? new Promise((done) => setTimeout(done, 500)).then(() => fetchNow(url, opts))
			: fetchNow(url, opts);
		navigate("/alpha/-/");
		navigate("/beta/-/");
	})()`)
	p.waitFor("#tree .row")
	time.Sleep(700 * time.Millisecond)
	p.expect(`[...document.querySelectorAll("#tree .row .name")].map(n => n.textContent).join()`, "README.md")
	p.expect("location.pathname", "/beta/-/")
}

func testTree(p *page) {
	p.open("/alpha/-/")
	p.waitFor("#tree .row")
	p.waitFor(".markdown h1")
	rowClass := func(name string) string {
		return fmt.Sprintf(`[...document.querySelectorAll("#tree .row")].find(r => r.querySelector(".name").textContent === %q)?.className`, name)
	}
	p.expectContains(rowClass("docs"), "change-M")
	p.expectContains(rowClass("new.txt"), "change-U")
	p.expect(`document.querySelector("#tree .change-U .git-mark").textContent`, "U")
	p.do(chromedp.Click(chromedp.JSPath(`[...document.querySelectorAll("#tree button.row")].find(r => r.textContent.trim() === "docs")`)))
	p.wait(rowClass("guide.md") + `?.includes("change-M")`)
	p.expect(`document.querySelector(".file-head .meta").textContent`, "5 folders · 10 files")
}

func testBlame(p *page) {
	p.open("/alpha/-/app/models/user.rb")
	p.waitFor(".source .line")
	p.expect(`getComputedStyle(document.querySelector("#L3").parentElement).getPropertyValue("--levels")`, "2")
	p.waitFor(".last-commit:not([hidden])")
	p.expectContains(`document.querySelector(".last-commit").textContent`, "You, ")
	p.expect(`document.querySelector(".last-commit a").href`, "https://github.com/example/alpha/issues/34")

	p.click("#L10 ~ .cl")
	p.waitFor(".line.current .blame")
	p.expectContains(`document.querySelector(".line.current .blame").textContent`, "• feat(user): say goodbye (#34)")
	p.click("#L2 ~ .cl")
	p.wait(`document.querySelector(".line.current .ln").id === "L2" && document.querySelector(".line.current .blame")`)
	p.expectContains(`document.querySelector(".line.current .blame").textContent`, "• alpha")
	p.expect(`document.querySelectorAll(".blame").length`, "1")

	p.hover(".line.current .blame")
	p.waitFor("#commit-card:popover-open .card-subject")
	p.expect(`document.querySelector("#commit-card .card-subject").textContent`, "alpha")
	p.do(chromedp.MouseEvent(input.DispatchMouseEventTypeMouseMoved, 5, 790))
	p.wait(`!document.querySelector("#commit-card").matches(":popover-open")`)

	p.click("#L10 ~ .cl")
	p.wait(`document.querySelector(".line.current .blame")?.textContent.includes("goodbye")`)
	p.hover(".line.current .blame")
	p.waitFor("#commit-card:popover-open .card-body")
	p.expect(`document.querySelector("#commit-card .card-body a").href`, "https://github.com/example/alpha/issues/12")
	p.expectContains(`document.querySelector("#commit-card .card-foot a").href`, "https://github.com/example/alpha/commit/")

	p.open("/alpha/-/new.txt")
	p.waitFor(".source .line")
	p.click("#L1 ~ .cl")
	p.waitFor(".line.current .blame")
	p.expect(`document.querySelector(".line.current .blame").textContent`, "You • Not committed yet")
}

func testLinesAndCopying(p *page) {
	p.open("/alpha/-/app/models/user.rb")
	p.waitFor(".source .line")
	p.click("#L2 a")
	p.clickWith("#L4 a", chromedp.ButtonModifiers(chromedp.ModifierShift))
	p.expect("location.hash", "#L2-L4")
	p.expect(`[...document.querySelectorAll(".line.hl .ln")].map(l => l.id).join()`, "L2,L3,L4")
	p.expect(`getComputedStyle(document.querySelector(".source .ln")).position`, "sticky")

	p.click("button[popovertarget=copy-menu]")
	p.click("#copy-menu button:nth-child(2)")
	p.expect("window.copied", "https://github.com/example/alpha/blob/main/app/models/user.rb#L2-L4")
	p.click("button[popovertarget=copy-menu]")
	p.click("#copy-menu button:nth-child(1)")
	p.expect("window.copied", "app/models/user.rb")
	p.expect(`document.querySelector("#toast").textContent`, "Copied app/models/user.rb")
}

func testOccurrencesAndWrap(p *page) {
	p.open("/alpha/-/app/models/user.rb")
	p.waitFor(".source .line")
	x, y := p.center("#L2 ~ .cl .k")
	p.do(chromedp.MouseClickXY(x, y, chromedp.ClickCount(2)))
	p.wait(`CSS.highlights.get("occurrence")?.size === 2`)

	p.click("#wrap")
	p.expect(`document.querySelector(".source").classList.contains("wrap")`, "true")
	p.open("/alpha/-/app/models/user.rb")
	p.waitFor(".source.wrap")
	p.do(chromedp.KeyEvent("z", chromedp.KeyModifiers(chromedp.ModifierAlt)))
	p.expect(`document.querySelector(".source").classList.contains("wrap")`, "false")
}

func testChanges(p *page) {
	p.open("/alpha/-/docs/guide.md?view=source")
	p.waitFor(".line.chg-added")
	p.expect(`[...document.querySelectorAll(".source .line")].map(l => [...l.classList].filter(c => c.startsWith("chg")).join("")).join()`,
		"chg-modified,,,chg-deleted,chg-added")

	p.do(chromedp.Click(chromedp.JSPath(`[...document.querySelectorAll(".view-toggle button")].find(b => b.textContent === "Changes")`)))
	p.waitFor(".diff .dline")
	p.expect("location.search", "?view=changes")
	p.expect(`[...document.querySelectorAll(".diff .dline")].map(l => l.classList[1]).join()`, "removed,added,context,context,removed,context,added")
	p.click(".diff .dline.added a.dn")
	p.wait(`location.search === "?view=source" && location.hash === "#L1"`)

	p.open("/alpha/-/app/models/user.rb?view=changes")
	p.wait(`document.querySelector(".message")?.textContent === "No changes since the last commit."`)
}

func testHistory(p *page) {
	p.open("/alpha/-/app/models/user.rb")
	p.waitFor(".source .line")
	p.click("button[popovertarget=history-menu]")
	p.waitFor("#history-menu .history-item")
	p.expect(`[...document.querySelectorAll("#history-menu .history-subject")].map(s => s.textContent).join("|")`, "feat(user): say goodbye (#34)|alpha")
	p.hover("#history-menu .history-item")
	p.waitFor("#commit-card:popover-open .card-body")
	p.expect(`(() => { const c = document.querySelector("#commit-card").getBoundingClientRect(); const m = document.querySelector("#history-menu").getBoundingClientRect(); return c.right <= m.left; })()`, "true")

	p.click("#history-menu .history-item")
	p.waitFor(".diff .dline")
	p.wait(`!document.querySelector("#commit-card").matches(":popover-open")`)
	p.expectContains("location.search", "?view=changes&commit=")
	p.expectContains(`document.querySelector(".notice").textContent`, "This file's changes in feat(user): say goodbye (#34), by you")
	p.expect(`document.querySelectorAll(".diff .dline.added").length`, "6")
}

func testMarkdownPage(p *page) {
	p.open("/alpha/-/README.md")
	p.waitFor(".markdown h1")
	p.expect(`document.querySelectorAll(".markdown script").length`, "0")
	p.expect(`document.querySelectorAll(".markdown a[href^='javascript:' i]").length`, "0")
	p.expectContains(`document.querySelector(".markdown").textContent`, "javascript:alert(1)")
	p.waitFor(".markdown img[src^='blob:']")
	p.click("button[popovertarget=outline-menu]")
	p.expect(`[...document.querySelectorAll("#outline-menu button")].map(b => b.textContent).join()`, "Alpha,Finder")
	p.click("#outline-menu button:nth-child(2)")
	p.expect("location.hash", "#md-finder")
	// Scrolling to a heading or link stops below the sticky header.
	p.wait(`getComputedStyle(document.querySelector("#content")).scrollPaddingTop === document.querySelector(".file-head").offsetHeight + "px"`)

	p.hover(".code-block")
	p.click(".code-block .copy-code")
	p.expectContains("window.copied", `println("hi")`)

	p.click(`.markdown a[href$="user.rb#L3"]`)
	p.wait(`location.pathname.endsWith("/user.rb") && document.querySelector(".line.hl .ln")?.id === "L3"`)
}

func testFinder(p *page) {
	p.open("/alpha/-/docs/logo.png")
	p.waitFor(".image-view img")
	p.open("/alpha/-/big.txt")
	p.waitFor(".source .line")
	p.do(chromedp.KeyEvent("p", chromedp.KeyModifiers(chromedp.ModifierCtrl)))
	p.waitFor("#finder[open]")
	p.expectContains(`document.querySelector("#finder-list li").textContent`, "logo.pngdocsrecently opened")
	p.typeKeys("#finder-input", "usrb")
	p.expectContains(`document.querySelector("#finder-list li.active").textContent`, "user.rb")
	p.do(chromedp.KeyEvent("\r"))
	p.wait(`location.pathname === "/alpha/-/app/models/user.rb"`)
}

func testSearchPage(p *page) {
	p.open("/alpha/-/")
	p.waitFor("#tree .row")
	p.do(chromedp.KeyEvent("f", chromedp.KeyModifiers(chromedp.ModifierCtrl, chromedp.ModifierShift)))
	p.wait(`document.activeElement.id === "search-input"`)
	done := `/match/.test(document.querySelector("#search-status").textContent) && !/Searching/.test(document.querySelector("#search-status").textContent)`
	results := `[...document.querySelectorAll(".search-file .path")].map(a => a.textContent).sort().join()`
	p.typeKeys("#search-input", "needle")
	p.wait(done)
	p.expect(results, "app/models/user.rb,new.txt")

	p.click("#search-more")
	p.typeKeys("#search-include", "*.txt")
	p.wait(done + ` && document.querySelectorAll(".search-file").length === 1`)
	p.expect(results, "new.txt")

	p.click(".search-file a.hit")
	p.wait(`location.pathname.endsWith("/new.txt") && document.querySelector(".line.hl")`)
}

func testSidebar(p *page) {
	p.open("/alpha/-/")
	p.waitFor("#tree .row")
	width := `Math.round(document.querySelector("#side").getBoundingClientRect().width)`
	p.expect(width, "300")
	x, y := p.center("#resizer")
	p.do(
		chromedp.MouseEvent(input.DispatchMouseEventTypeMousePressed, x, y, chromedp.ButtonLeft),
		chromedp.MouseEvent(input.DispatchMouseEventTypeMouseMoved, x+100, y, chromedp.ButtonLeft),
		chromedp.MouseEvent(input.DispatchMouseEventTypeMouseReleased, x+100, y, chromedp.ButtonLeft),
	)
	p.expect(fmt.Sprintf("Math.abs(%s - 400) <= 2", width), "true")
	p.do(chromedp.DoubleClick(chromedp.CSS("#resizer")))
	p.expect(width, "300")
}

func testRefreshOnReturn(p *page) {
	file := filepath.Join(fixtureSrc, "alpha", "new.txt")
	before, err := os.ReadFile(file)
	if err != nil {
		p.t.Fatal(err)
	}
	p.t.Cleanup(func() { os.WriteFile(file, before, 0o644) })

	p.open("/alpha/-/new.txt")
	p.waitFor(".source .line")
	p.expect(`document.querySelectorAll(".source .line").length`, "1")
	if err := os.WriteFile(file, append(before, "a line written while the tab was away\n"...), 0o644); err != nil {
		p.t.Fatal(err)
	}
	// A return within two seconds of the last refresh is ignored.
	time.Sleep(2100 * time.Millisecond)
	p.js(`window.dispatchEvent(new Event("focus"))`)
	p.wait(`document.querySelectorAll(".source .line").length === 2`)

	// The repo list's uncommitted counts refresh too.
	p.open("/")
	p.wait(`document.querySelector("a[data-repo=alpha] .uncommitted")`)
	p.expect(`document.querySelectorAll("a[data-repo=beta] .uncommitted").length`, "0")
	extra := filepath.Join(fixtureSrc, "beta", "extra.txt")
	if err := os.WriteFile(extra, []byte("new\n"), 0o644); err != nil {
		p.t.Fatal(err)
	}
	p.t.Cleanup(func() { os.Remove(extra) })
	time.Sleep(2100 * time.Millisecond)
	p.js(`window.dispatchEvent(new Event("focus"))`)
	p.wait(`document.querySelector("a[data-repo=beta] .uncommitted")?.textContent === "1 uncommitted"`)
}

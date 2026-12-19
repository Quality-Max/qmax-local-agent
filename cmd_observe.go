package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	goruntime "runtime"

	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
)

// cmd_observe.go — Guided Discovery M0 capture spike (v2).
//
// Launches the user's real (visible) Chrome and records a human-walked flow as
// a RawWalk: every click / Enter-key / change / submit with the raw element
// payload, ancestor chain, and mechanically generated selector candidates with
// document-uniqueness COUNTS. No ranking, no fusion, no synthesis — per the v2
// trust boundary (docs/GUIDED_DISCOVERY.md §3) all scoring lives in the closed
// backend engine; this shim is deliberately dumb and open-source-safe.
//
// v2 hardening over the v1 spike:
//   - capture script runs in an ISOLATED WORLD (page JS cannot see or spoof
//     the binding — poisoning defense)
//   - composedPath()[0] as true target (shadow-DOM safe) + ancestor chain so
//     the backend can normalize span-inside-button
//   - SPA navigations observed Go-side via CDP (Page.navigatedWithinDocument /
//     Page.frameNavigated) — no History-API monkeypatching in the page
//   - keydown Enter/Tab captured (keyboard-submitted forms)
//   - secrets (password / cc autocomplete) redacted at the script boundary;
//     outerHTML capped at 2KB, text capped — data minimization

const observeWorldName = "__qmax_observe_world"

const observeJS = `
(function(){
  if (window.__qmaxObserveInstalled) return;
  window.__qmaxObserveInstalled = true;
  var MAX_HTML = 2048, MAX_TEXT = 120;
  function emit(o){ try { __qmaxObserve(JSON.stringify(o)); } catch(e){} }
  function cap(s, n){ s = s || ''; return s.length > n ? s.slice(0, n) : s; }
  function attrs(el){
    var out = {};
    if (el.attributes) {
      var secret = isSecret(el);
      for (var i = 0; i < el.attributes.length && i < 30; i++) {
        var a = el.attributes[i];
        // A framework that mirrors the typed text into the value ATTRIBUTE
        // would otherwise smuggle a password past the redaction that clears
        // target.value and outerHtml. Observed on saucedemo's login form.
        if (secret && a.name.toLowerCase() === 'value') { out[a.name] = '[redacted]'; continue; }
        out[a.name] = cap(a.value, 200);
      }
    }
    return out;
  }
  // outerHTML with every field value stripped. The step's own value travels in
  // target.value (already redacted when secret); letting values ride along
  // inside markup leaks the password through any ANCESTOR's outerHtml — a
  // <form> serialises the password input verbatim — and needlessly ships other
  // fields' data. Values here are for structure, not content.
  function safeOuterHtml(el){
    try {
      var c = el.cloneNode(true);
      var fields = [];
      if (c.tagName && /^(INPUT|TEXTAREA|SELECT)$/.test(c.tagName)) fields.push(c);
      if (c.querySelectorAll) {
        fields = fields.concat(Array.prototype.slice.call(c.querySelectorAll('input,textarea,select')));
      }
      for (var i = 0; i < fields.length; i++) {
        if (fields[i].hasAttribute && fields[i].hasAttribute('value')) {
          fields[i].setAttribute('value', '[redacted]');
        }
      }
      return cap(c.outerHTML || '', MAX_HTML);
    } catch(e) { return ''; }
  }
  function cssPath(el){
    if(!el || el.nodeType!==1) return '';
    var parts=[];
    while(el && el.nodeType===1 && parts.length<6){
      var sel=el.nodeName.toLowerCase();
      if(el.id){ sel += '#'+CSS.escape(el.id); parts.unshift(sel); break; }
      var p=el.parentNode;
      if(p && p.children){
        var sibs=Array.prototype.filter.call(p.children,function(c){return c.nodeName===el.nodeName;});
        if(sibs.length>1){ sel += ':nth-of-type('+(Array.prototype.indexOf.call(sibs,el)+1)+')'; }
      }
      parts.unshift(sel);
      el=el.parentNode;
    }
    return parts.join(' > ');
  }
  function count(sel){
    try { return document.querySelectorAll(sel).length; } catch(e){ return -1; }
  }
  // Text of the <label> bound to a control, explicitly or by wrapping.
  function labelText(el){
    if(el.id){
      try {
        var l=document.querySelector('label[for="'+CSS.escape(el.id)+'"]');
        if(l) return (l.textContent||'').trim();
      } catch(e){}
    }
    var w=el.closest ? el.closest('label') : null;
    return w ? (w.textContent||'').trim() : '';
  }
  // Accessible name, roughly following how a browser derives one. Form controls
  // have NO textContent, so without this every role-name/label candidate is
  // dropped for exactly the elements a business flow is made of (inputs,
  // submit buttons) — verified against saucedemo's login form.
  function accName(el){
    var t=(el.getAttribute('aria-label')||'').trim();
    if(t) return t;
    var lb=el.getAttribute('aria-labelledby');
    if(lb){
      var parts=[];
      lb.split(/\s+/).forEach(function(id){
        var n=document.getElementById(id);
        if(n) parts.push((n.textContent||'').trim());
      });
      t=parts.join(' ').trim();
      if(t) return t;
    }
    t=labelText(el);
    if(t) return t;
    var tag=el.nodeName.toLowerCase();
    var type=(el.getAttribute('type')||'').toLowerCase();
    if(tag==='input' && (type==='submit'||type==='button'||type==='reset')){
      t=(el.value||'').trim();
      if(t) return t;
    }
    t=(el.getAttribute('placeholder')||'').trim();
    if(t) return t;
    t=(el.getAttribute('title')||'').trim();
    if(t) return t;
    if(tag==='button'||tag==='a'||tag==='summary'||tag==='option'){
      t=(el.textContent||'').trim();
      if(t) return t;
    }
    return '';
  }
  // Explicit role, else the implicit role of the tag/type.
  function role(el){
    var r=(el.getAttribute('role')||'').trim();
    if(r) return r;
    var tag=el.nodeName.toLowerCase();
    var type=(el.getAttribute('type')||'').toLowerCase();
    if(tag==='a') return el.hasAttribute('href') ? 'link' : '';
    if(tag==='button') return 'button';
    if(tag==='select') return 'combobox';
    if(tag==='textarea') return 'textbox';
    if(tag==='input'){
      if(type==='submit'||type==='button'||type==='reset') return 'button';
      if(type==='checkbox') return 'checkbox';
      if(type==='radio') return 'radio';
      if(type==='search') return 'searchbox';
      if(type==='number') return 'spinbutton';
      if(type==='password') return 'textbox';
      if(type===''||type==='text'||type==='email'||type==='tel'||type==='url') return 'textbox';
      return '';
    }
    return '';
  }
  // Ambiguity counts for the strategies that are not CSS selectors, so
  // querySelectorAll cannot count them. A role+name locator matching six
  // "Add to cart" buttons is a strict-mode failure waiting to happen, and the
  // backend scorer can only know that if we count here — the page is the only
  // place that number exists. Still mechanical: counting, never ranking.
  var ROLE_SCAN='a,button,input,select,textarea,summary,option,[role],[tabindex]';
  var TEXT_SCAN=ROLE_SCAN+',label,div,span,p,li,td,th,h1,h2,h3,h4,h5,h6';
  var SCAN_CAP=3000;
  function countRoleName(r, an){
    if(!r || !an) return -1;
    var all=document.querySelectorAll(ROLE_SCAN);
    if(all.length>SCAN_CAP) return -1; // too large to count honestly
    var n=0;
    for(var i=0;i<all.length;i++){
      if(role(all[i])===r && accName(all[i])===an) n++;
    }
    return n;
  }
  function countText(txt){
    if(!txt) return -1;
    var all=document.querySelectorAll(TEXT_SCAN);
    if(all.length>SCAN_CAP) return -1;
    var n=0;
    for(var i=0;i<all.length;i++){
      var e=all[i];
      if((e.textContent||'').trim()!==txt) continue;
      // Count only the innermost match, or every ancestor of a matching button
      // would inflate the number and misrepresent the ambiguity.
      var nested=false;
      for(var j=0;j<e.children.length;j++){
        if((e.children[j].textContent||'').trim()===txt){ nested=true; break; }
      }
      if(!nested) n++;
    }
    return n;
  }
  // Mechanical candidate GENERATION + uniqueness counts only. No ranking —
  // stability scoring is the backend's job (needs cross-session data anyway).
  function candidates(el){
    var out=[];
    function add(strategy, sel){ if(sel) out.push({strategy:strategy, value:sel, matches:count(sel)}); }
    var dt=el.getAttribute('data-test')||el.getAttribute('data-testid');
    if(dt) add('data-test','[data-test="'+dt+'"], [data-testid="'+dt+'"]');
    if(el.id) add('id','#'+CSS.escape(el.id));
    var al=el.getAttribute('aria-label');
    if(al) add('aria-label','[aria-label="'+al+'"]');
    var nm=el.getAttribute('name');
    if(nm) add('name',el.nodeName.toLowerCase()+'[name="'+nm+'"]');
    var ph=el.getAttribute('placeholder');
    if(ph) add('placeholder','[placeholder="'+ph+'"]');
    var lt=labelText(el);
    if(lt && lt.length<80) out.push({strategy:'label', value:lt, matches:-1});
    // role+name is Playwright's most durable locator — but only when it is
    // unambiguous, hence the real count. -1 means "could not count", never
    // "unique".
    var an=accName(el), r=role(el);
    if(r && an && an.length<80) out.push({strategy:'role-name', value:r+':'+an, matches:countRoleName(r,an)});
    add('css-path', cssPath(el));
    var txt=(el.textContent||'').trim();
    if(txt && txt.length<40) out.push({strategy:'text', value:txt, matches:countText(txt)});
    return out;
  }
  function isSecret(el){
    var t=(el.getAttribute && (el.getAttribute('type')||'')).toLowerCase();
    var ac=(el.getAttribute && (el.getAttribute('autocomplete')||'')).toLowerCase();
    return t==='password' || ac.indexOf('cc-')===0 || ac.indexOf('password')>=0;
  }
  function ancestors(el){
    var out=[], p=el.parentElement;
    while(p && p.nodeType===1 && out.length<5){
      out.push({
        tag:p.nodeName.toLowerCase(),
        id:p.id||'', cls:cap(p.className&&p.className.toString?p.className.toString():'',80),
        role:p.getAttribute('role')||'',
        dataTest:p.getAttribute('data-test')||p.getAttribute('data-testid')||'',
        ariaLabel:p.getAttribute('aria-label')||'',
        name:p.getAttribute('name')||'',
        text:cap((p.textContent||'').trim(), 60)
      });
      p=p.parentElement;
    }
    return out;
  }
  function record(type, ev, extra){
    var el = (ev && ev.composedPath && ev.composedPath()[0]) || (ev && ev.target);
    if(!el || el.nodeType!==1){ el = ev && ev.target && ev.target.nodeType===1 ? ev.target : null; }
    if(!el){ emit({ts:Date.now(),type:type,url:location.href}); return; }
    var secret = isSecret(el);
    var val = ('value' in el) ? el.value : undefined;
    var b = el.getBoundingClientRect ? el.getBoundingClientRect() : {x:0,y:0,width:0,height:0};
    var step = {
      ts: Date.now(), type: type, url: location.href,
      target: {
        tag: el.nodeName.toLowerCase(),
        attributes: attrs(el),
        accessibleName: cap(accName(el), MAX_TEXT),
        role: role(el),
        text: cap((el.textContent||'').trim(), MAX_TEXT),
        value: secret ? null : (val === undefined ? null : cap(String(val), 200)),
        secret: secret,
        boundingBox: {x:Math.round(b.x),y:Math.round(b.y),w:Math.round(b.width),h:Math.round(b.height)},
        outerHtml: secret ? '' : safeOuterHtml(el)
      },
      ancestors: ancestors(el),
      candidates: candidates(el)
    };
    if (extra) { for (var k in extra) step[k] = extra[k]; }
    emit(step);
  }
  document.addEventListener('click',  function(e){ record('click', e); }, true);
  document.addEventListener('change', function(e){ record('change', e); }, true);
  document.addEventListener('submit', function(e){ record('submit', e); }, true);
  document.addEventListener('keydown', function(e){
    if (e.key === 'Enter' || e.key === 'Tab') record('keydown', e, {key: e.key});
  }, true);
})();
`

type rawStep map[string]interface{}

// rawWalk is the M0 slice of the RawWalk artifact (docs/GUIDED_DISCOVERY.md §2).
// The backend engine derives the GuidedFlow from this; the shim never judges.
type rawWalk struct {
	SessionID   string    `json:"session_id"`
	ProjectID   string    `json:"project_id,omitempty"`
	Name        string    `json:"name"`
	StartURL    string    `json:"start_url"`
	StartedAt   string    `json:"started_at"`
	Browser     string    `json:"browser"`
	ShimVersion string    `json:"shim_version"`
	Steps       []rawStep `json:"steps"`
}

// browserStartTimeout is how long to wait for Chrome to report its DevTools
// URL. Override with QMAX_OBSERVE_START_TIMEOUT (e.g. "90s") on slow machines.
func browserStartTimeout() time.Duration {
	if v := os.Getenv("QMAX_OBSERVE_START_TIMEOUT"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			return d
		}
	}
	return 60 * time.Second
}

func cmdObserve(args []string) {
	fs := flag.NewFlagSet("observe", flag.ExitOnError)
	name := fs.String("name", "Recorded flow", "Name for the recorded walk")
	projectID := fs.String("project-id", "", "Optional project ID to associate")
	output := fs.String("output", "raw-walk.json", "File path to write the RawWalk JSON")
	urlFlag := fs.String("url", "", "Target URL to start recording from")
	_ = fs.Parse(args) // ExitOnError handles invalid flags.

	targetURL := *urlFlag
	if targetURL == "" {
		targetURL = fs.Arg(0)
	}
	if targetURL == "" {
		fmt.Fprintln(os.Stderr, "Error: URL argument is required")
		fmt.Fprintln(os.Stderr, "Usage: qmax observe [--name NAME] [--project-id ID] [--output FILE] <url>")
		os.Exit(1)
	}

	var (
		mu    sync.Mutex
		steps []rawStep
	)
	addStep := func(s rawStep) int {
		mu.Lock()
		defer mu.Unlock()
		steps = append(steps, s)
		return len(steps)
	}
	// addNavStep collapses consecutive navigation events for the same URL.
	// A single page load fires both frameNavigated and navigatedWithinDocument,
	// which would otherwise record one navigation twice and inflate the walk.
	// Returns 0 when the event was folded into the previous step.
	addNavStep := func(s rawStep) int {
		mu.Lock()
		defer mu.Unlock()
		if n := len(steps); n > 0 {
			prev := steps[n-1]
			prevType, _ := prev["type"].(string)
			if prevType == "navigate" || prevType == "spa_navigate" {
				if prev["url"] == s["url"] {
					return 0
				}
			}
		}
		steps = append(steps, s)
		return len(steps)
	}

	fmt.Println("Launching Chrome...")
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.Flag("headless", false),
		chromedp.Flag("disable-gpu", false),
		// A headful Chrome creating a fresh profile can take well over
		// chromedp's 20s default to print its DevTools URL on a busy machine;
		// a startup timeout is not the place to be stingy.
		chromedp.WSURLReadTimeout(browserStartTimeout()),
	)
	// QMAX_OBSERVE_DEBUG=1 forwards Chrome's own stdout/stderr so a failed
	// launch shows the browser's reason instead of just a timeout.
	if isTruthy(os.Getenv("QMAX_OBSERVE_DEBUG")) {
		opts = append(opts, chromedp.CombinedOutput(os.Stderr))
	}
	allocCtx, allocCancel := chromedp.NewExecAllocator(context.Background(), opts...)
	defer allocCancel()

	ctx, cancel := chromedp.NewContext(allocCtx,
		chromedp.WithLogf(func(string, ...interface{}) {}),
		chromedp.WithErrorf(func(string, ...interface{}) {}),
	)
	defer cancel()

	chromedp.ListenTarget(ctx, func(ev interface{}) {
		switch e := ev.(type) {
		case *runtime.EventBindingCalled:
			if e.Name != "__qmaxObserve" {
				return
			}
			var step rawStep
			if err := json.Unmarshal([]byte(e.Payload), &step); err != nil {
				return
			}
			n := addStep(step)
			printRawStep(n, step)
		case *page.EventNavigatedWithinDocument:
			// SPA route change (pushState / hash) — observed from CDP, not the page.
			if n := addNavStep(rawStep{
				"ts": time.Now().UnixMilli(), "type": "spa_navigate", "url": e.URL,
			}); n > 0 {
				fmt.Printf("  %2d  spa-nav   %s\n", n, e.URL)
			}
		case *page.EventFrameNavigated:
			if e.Frame == nil || e.Frame.ParentID != "" {
				return // main frame only for M0; iframes are an M2 gap
			}
			if n := addNavStep(rawStep{
				"ts": time.Now().UnixMilli(), "type": "navigate", "url": e.Frame.URL,
			}); n > 0 {
				fmt.Printf("  %2d  navigate  %s\n", n, e.Frame.URL)
			}
		}
	})

	// Register the binding and capture script in a named ISOLATED world: the
	// DOM (and its events) are shared with the page, but page JS cannot see or
	// call the binding — closes the event-spoofing/poisoning path.
	if err := chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		if err := runtime.Enable().Do(ctx); err != nil {
			return err
		}
		if err := page.Enable().Do(ctx); err != nil {
			return err
		}
		if err := runtime.AddBinding("__qmaxObserve").
			WithExecutionContextName(observeWorldName).Do(ctx); err != nil {
			return err
		}
		_, err := page.AddScriptToEvaluateOnNewDocument(observeJS).
			WithWorldName(observeWorldName).Do(ctx)
		return err
	})); err != nil {
		fmt.Fprintf(os.Stderr, "Error setting up capture: %v\n", err)
		if strings.Contains(err.Error(), "websocket url timeout") {
			// Chrome never reported its DevTools URL. The usual cause on Apple
			// Silicon is an x86_64 qmax binary: macOS then starts the x64 Chrome
			// slice under Rosetta, whose first launch can take minutes.
			fmt.Fprintf(os.Stderr, "\nChrome did not report a DevTools URL in time.\n")
			if goruntime.GOOS == "darwin" && goruntime.GOARCH == "amd64" {
				fmt.Fprintf(os.Stderr,
					"  This binary is x86_64. On Apple Silicon that launches Chrome under\n"+
						"  Rosetta, which is slow and unsupported. Rebuild native:\n"+
						"      GOARCH=arm64 go build -o qmax .\n")
			}
			fmt.Fprintf(os.Stderr,
				"  Other things to check: Chrome is installed; raise the wait with\n"+
					"  QMAX_OBSERVE_START_TIMEOUT=120s; see Chrome's own output with\n"+
					"  QMAX_OBSERVE_DEBUG=1.\n")
		}
		os.Exit(1)
	}

	fmt.Printf("Navigating to %s\n", targetURL)
	if err := chromedp.Run(ctx, chromedp.Navigate(targetURL)); err != nil {
		fmt.Fprintf(os.Stderr, "Error navigating: %v\n", err)
		os.Exit(1)
	}

	fmt.Println("\nRecording. Walk the workflow in the Chrome window —")
	fmt.Println("clicks, inputs, submits, and navigations are being captured.")
	fmt.Println("(Password and card fields are redacted and never recorded.)")
	fmt.Print("\nPress ENTER when the flow is complete...")

	// A walk ends three ways: ENTER here, closing the browser window, or Ctrl-C.
	// All three must produce the artifact. os.Stdin.Read blocks in a syscall, so
	// waiting on it directly meant closing Chrome — the natural gesture — hung
	// forever, and the Ctrl-C that followed killed the process before anything
	// was written. Wait on all three, and autosave so even a hard kill leaves
	// the walk on disk.
	outPath := *output
	if abs, absErr := filepath.Abs(outPath); absErr == nil {
		outPath = abs
	}
	startedAt := time.Now().UTC()
	sessionID := fmt.Sprintf("walk-%d", startedAt.Unix())

	save := func() (int, error) {
		mu.Lock()
		snapshot := make([]rawStep, len(steps))
		copy(snapshot, steps)
		mu.Unlock()

		blob, marshalErr := json.MarshalIndent(rawWalk{
			SessionID:   sessionID,
			ProjectID:   *projectID,
			Name:        *name,
			StartURL:    targetURL,
			StartedAt:   startedAt.Format(time.RFC3339),
			Browser:     "chrome",
			ShimVersion: Version,
			Steps:       snapshot,
		}, "", "  ")
		if marshalErr != nil {
			return 0, marshalErr
		}
		// Write via a temp file and rename, so an interrupt mid-write can't
		// leave a half-written artifact behind.
		tmp := outPath + ".tmp"
		if writeErr := os.WriteFile(tmp, blob, 0600); writeErr != nil {
			return 0, writeErr
		}
		return len(snapshot), os.Rename(tmp, outPath)
	}

	enter := make(chan struct{}, 1)
	go func() {
		buf := make([]byte, 1)
		for {
			n, readErr := os.Stdin.Read(buf)
			if n > 0 && buf[0] == '\n' {
				enter <- struct{}{}
				return
			}
			if readErr != nil {
				return // piped/closed stdin: the other two exits still apply
			}
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	autosave := time.NewTicker(10 * time.Second)
	defer autosave.Stop()

	reason := "finished"
wait:
	for {
		select {
		case <-enter:
			break wait
		case <-ctx.Done():
			reason = "browser closed"
			break wait
		case <-sigCh:
			reason = "interrupted"
			break wait
		case <-autosave.C:
			_, _ = save() // best effort; the final save below reports errors
		}
	}

	cancel()
	allocCancel()

	n, err := save()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error writing %s: %v\n", outPath, err)
		os.Exit(1)
	}

	fmt.Printf("\nCaptured %d raw steps (%s) → %s\n", n, reason, outPath)
	fmt.Println("Next: upload to the backend engine (M1) to derive the GuidedFlow.")
}

// stepLabel renders a captured step's target for the live timeline — the
// surface the human reads while walking — and reports whether the value was
// redacted. Display only: it never feeds selector candidates.
func stepLabel(s rawStep) (label string, secret bool) {
	if tgt, ok := s["target"].(map[string]interface{}); ok {
		str := func(k string) string { v, _ := tgt[k].(string); return strings.TrimSpace(v) }
		attr := func(k string) string {
			m, _ := tgt["attributes"].(map[string]interface{})
			v, _ := m[k].(string)
			return strings.TrimSpace(v)
		}
		// Prefer the accessible name: a form control's textContent is empty, and
		// a <form>'s is every word it contains — both make a useless label.
		named := str("accessibleName")
		if named == "" {
			// Long text is truncated below rather than dropped: seeing what you
			// clicked beats seeing "div", even for a container.
			if t := str("text"); t != "" && str("tag") != "form" {
				named = t
			}
		}
		// Display-only fallbacks, for apps that ship neither label, aria-label,
		// nor placeholder. Deliberately NOT folded into accessibleName: a
		// data-test or name attribute is not an accessible name, and feeding it
		// to the role-name candidate would emit a locator that never matches.
		if named == "" {
			for _, k := range []string{"data-test", "data-testid", "name"} {
				if v := attr(k); v != "" {
					named = v
					break
				}
			}
		}
		switch r := str("role"); {
		case named == "":
			label = str("tag")
		case r != "":
			label = r + " \"" + named + "\""
		default:
			label = named
		}
		secret, _ = tgt["secret"].(bool)
	}
	// Rune-safe: page text is frequently non-ASCII, and slicing bytes would
	// leave a mangled character at the cut.
	if r := []rune(label); len(r) > 48 {
		label = string(r[:48]) + "…"
	}
	return label, secret
}

func printRawStep(n int, s rawStep) {
	t, _ := s["type"].(string)
	label, secret := stepLabel(s)
	switch t {
	case "change":
		val := "•••"
		if !secret {
			if tgt, ok := s["target"].(map[string]interface{}); ok {
				if v, ok := tgt["value"].(string); ok {
					val = v
				}
			}
		}
		fmt.Printf("  %2d  change    %s = %s\n", n, label, val)
	default:
		fmt.Printf("  %2d  %-9s %s\n", n, t, label)
	}
}

package main

import (
	"strings"
	"testing"
)

func TestAnalyzeSpanLexerEdges(t *testing.T) {
	for _, tc := range []struct {
		name string
		code string
		want []string
	}{
		{"regex after control paren", `if(a)/["']/.test(b);`, []string{"a", "b"}},
		{"regex after block", `if(a){b()}/["']/.test(c);`, []string{"a", "b", "c"}},
		{"template interpolation", "var x=`a${foo}${bar.baz}d`;", []string{"foo", "bar"}},
		{"declaration leak after brace", `if(a){var x=1}if(b){foo(),bar()}`, []string{"a", "b", "foo", "bar"}},
		{"regex after property keyword", `obj.in/2;try{}catch{}/["']/.test(x);function* f(){}/["']/.test(y);`, []string{"x", "y"}},
		{"regex after function star", `function* f(a){return a / 2}/["']/.test(y);`, []string{"y"}},
		{"destructuring and spread", `const [a,b]=helper;const {x}=g.dep;fn(...dep);`, []string{"helper", "g", "fn", "dep"}},
		{"template comma expression", "var x=`${a(),dep}`;", []string{"a", "dep"}},
		{"for in destructuring", `for(const [a] in obj) use(a);`, []string{"obj", "use"}},
		{"for of destructuring", `for(const {a} of obj) use(a);`, []string{"obj", "use"}},
		{"regex after block and class", `{a();}/["']/.test(x);class C{}/["']/.test(y);`, []string{"x", "y"}},
		{"class extends member and array and call", `class C extends g.Base {}/["']/.test(x);class D extends a[0] {}/["']/.test(y);class E extends fn("x") {}/["']/.test(z);`, []string{"x", "y", "z"}},
		{"object class key does not poison following braces", `var o={class:a,b:{c:1}/2,dep:foo};`, []string{"a", "foo"}},
		{"labeled block regex", `L: {a();}/["']/.test(x);`, []string{"x"}},
		{"case block regex", `switch(v){case 1:{a();}/["']/.test(x);}`, []string{"x"}},
		{"arrow body inner block regex", `var f=()=>{ {a();}/["']/.test(x); };`, []string{"x"}},
		{"object case key", `var o = { case: { a: 1 } / 2, dep: foo };`, []string{"foo"}},
		{"switch case ternary colon", `switch (v) { case cond ? a : (b): { c(); } /["']/.test(x); }`, []string{"cond", "a", "b", "c", "x"}},
		{"switch case ternary object division", `switch(v){case c?d:{b:1}/2:e();} /["']/.test(x);`, []string{"c", "d", "e", "x"}},
		{"class extends function body", `class C extends (function(){ if(a) /["']/.test(x); var b=1; return Base; }) {} /["']/.test(y);`, []string{"a", "x", "Base", "y"}},
		{"class extends nested class", `class C extends (class Inner {}) {} /["']/.test(x);`, []string{"x"}},
		{"else labeled block regex", `if (a) b(); else L: { c(); } /["']/.test(x);`, []string{"a", "b", "c", "x"}},
		{"do labeled block regex", `do L: { { a(); } /["']/.test(x); } while (0);`, []string{"a", "x"}},
		{"arrow ASI regex", "var f=()=>{}\n/[\"']/.test(x);", []string{"x"}},
		{"class method shorthand block regex", `class C { m() { { a(); } /["']/.test(x); } }`, []string{"a", "x"}},
		{"for header object division", `for (; { a: 1 } / 2; ) {} var dep=foo;`, []string{"foo"}},
		{"class field nested class extends call", `class C { x = class D extends fn() { m() { { a(); } /["']/.test(y); } } z = { b: 1 } / 2; dep = foo; }`, []string{"fn", "a", "y", "foo"}},
		{"class field named class", `class C { class = { a: 1 } / 2; dep = foo; }`, []string{"foo"}},
		{"class method named class", `class C { class() {} y = { a: 1 } / 2; dep = foo; }`, []string{"foo"}},
		{"class method class no leak", `class C { class() {} class() {} } { var x = { a: 1 } / 2; var dep = foo; }`, []string{"foo"}},
		{"class field named switch", `class C { switch = { a: 1 } / 2; dep = foo; }`, []string{"foo"}},
		{"nested switch outer case block", `switch ((function(){ switch (a) { case 1: return 1; } })()) { case 1: { b(); } /["']/.test(x); }`, []string{"a", "b", "x"}},
		{"nested switch outer case ternary", `switch (v) { case (function(){ switch (a) { case 1: return 1; } })(): { b(); } /["']/.test(x); }`, []string{"a", "b", "x"}},
		{"object shorthand method regex", `var o = { m() { { a(); } /["']/.test(x); } };`, []string{"a", "x"}},
		{"object shorthand method labeled block regex", `var o = { m() { L: { a(); } /["']/.test(x); } };`, []string{"a", "x"}},
		{"switch default after ASI", "switch (v) { case 1: a()\n default: { b(); } /[\"']/.test(x); }", []string{"a", "b", "x"}},
		{"class ASI field names", "class C {\n static class\n class\n x = { a: 1 } / 2;\n dep = foo;\n}", []string{"foo"}},
		{"class keyword method after switch ASI", "class C { switch\n function() { {a();} /[\"']/.test(x); } }", []string{"a", "x"}},
		{"class extends template interpolation", "class C extends tag`${{b:1}/2}` {} /[\"']/.test(x);", []string{"x"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			refs, members := analyzeSpan([]byte(tc.code), jsStmt{start: 0, end: len(tc.code)})
			for _, want := range tc.want {
				if _, ok := refs[want]; !ok {
					t.Fatalf("missing ref %q in %v", want, refs)
				}
			}
			if tc.name == "destructuring and spread" {
				if _, ok := members["g.dep"]; !ok {
					t.Fatalf("missing member g.dep in %v", members)
				}
			}
		})
	}
}

func TestMatchedAlrYesCallAtEnd(t *testing.T) {
	src := []byte(`u.set("alr","yes")`)
	lex := newJSLexer(src, 0, len(src))
	var toks []jsTok
	for {
		tok := lex.next()
		if tok.kind == tokEOF {
			break
		}
		toks = append(toks, tok)
	}
	if !matchedAlrYesCall(src, toks, 0) {
		t.Fatal("last call statement not matched")
	}
}

func TestFindPlayerBodySkipsNamedFunction(t *testing.T) {
	src := []byte(`var a=(function helper(){});(function(g){var x=1;})(_yt_player);`)
	start, end, ok := findPlayerBody(src)
	if !ok || !strings.HasPrefix(string(src[start:end]), "var x=1;") {
		t.Fatalf("body = %q, ok=%v", src[start:end], ok)
	}
}

func TestFindPlayerBodySkipsCallbackBeforeMain(t *testing.T) {
	src := []byte(`foo(function(){}, (function(g){var x=1;})(_yt_player));`)
	start, end, ok := findPlayerBody(src)
	if !ok || !strings.HasPrefix(string(src[start:end]), "var x=1;") {
		t.Fatalf("body = %q, ok=%v", src[start:end], ok)
	}
}

func parseBodyStatements(t *testing.T, body string) ([]byte, []jsStmt) {
	t.Helper()
	src := []byte("var _yt_player={};(function(g){" + body + "})(_yt_player);")
	start, end, ok := findPlayerBody(src)
	if !ok {
		t.Fatal("body not recognized")
	}
	ts := &tokStream{lex: newJSLexer(src, start, end)}
	var stmts []jsStmt
	for {
		first := ts.next()
		if first.kind == tokEOF {
			break
		}
		stmt, _ := parseTopLevelStatement(ts, src, first)
		stmts = append(stmts, stmt)
	}
	return src, stmts
}

func TestCompoundStatementBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name  string
		body  string
		texts []string
	}{
		{
			"nested do in unbraced if",
			`if(a) do { b(); } while(c); var y=1;`,
			[]string{`if(a) do { b(); } while(c);`, `var y=1;`},
		},
		{
			"labeled do while",
			`L: do { b(); } while(c); var y=1;`,
			[]string{`L: do { b(); } while(c);`, `var y=1;`},
		},
		{
			"do inside block does not consume next while",
			`if(a){do{b()}while(c)} while(d){e()} var y=1;`,
			[]string{`if(a){do{b()}while(c)}`, `while(d){e()}`, `var y=1;`},
		},
		{
			"labeled if else",
			`L: if(a){b()}else{c()}var y=1;`,
			[]string{`L: if(a){b()}else{c()}`, `var y=1;`},
		},
		{
			"block does not swallow unary statement",
			`if(a){b()}!c&&d(); var y=1;`,
			[]string{`if(a){b()}`, `!c&&d();`, `var y=1;`},
		},
		{
			"function expression continues to comma",
			`if(a)x=function(){},y=1; var z=2;`,
			[]string{`if(a)x=function(){},y=1;`, `var z=2;`},
		},
		{
			"object literal continues to property",
			`if(a)x={b:1}.b; var y=1;`,
			[]string{`if(a)x={b:1}.b;`, `var y=1;`},
		},
		{
			"template in unbraced if",
			"if(a)x=`p${b}q`; var y=1;",
			[]string{"if(a)x=`p${b}q`;", `var y=1;`},
		},
		{
			"template with object in unbraced if",
			"if(a)x=`${{b:1}}`; var y=1;",
			[]string{"if(a)x=`${{b:1}}`;", `var y=1;`},
		},
		{
			"nested if else in while",
			`while(a) if(b){c()} else {d()} var y=1;`,
			[]string{`while(a) if(b){c()} else {d()}`, `var y=1;`},
		},
		{
			"nested try catch in for",
			`for(;;) try{a()} catch(e){b()} var y=1;`,
			[]string{`for(;;) try{a()} catch(e){b()}`, `var y=1;`},
		},
		{
			"nested if else in do while",
			`do if(a) b(); else c(); while(d); var y=1;`,
			[]string{`do if(a) b(); else c(); while(d);`, `var y=1;`},
		},
		{
			"nested try catch in if",
			`if(a) try{b()} catch(e){c()} var y=1;`,
			[]string{`if(a) try{b()} catch(e){c()}`, `var y=1;`},
		},
		{
			"multiple labels",
			`L1: L2: if(a){b()} else {c()} var y=1;`,
			[]string{`L1: L2: if(a){b()} else {c()}`, `var y=1;`},
		},
		{
			"optional chaining property do",
			`if(a) obj?.do(); while(b){c()} var y=1;`,
			[]string{`if(a) obj?.do();`, `while(b){c()}`, `var y=1;`},
		},
		{
			"function declaration does not swallow next statement",
			`function f(){}(x=1); var y=2;`,
			[]string{`function f(){}`, `(x=1);`, `var y=2;`},
		},
		{
			"class declaration does not swallow next statement",
			`class C{}(x=1); var y=2;`,
			[]string{`class C{}`, `(x=1);`, `var y=2;`},
		},
		{
			"block statement does not swallow next statement",
			`{a();}(x=1); var y=2;`,
			[]string{`{a();}`, `(x=1);`, `var y=2;`},
		},
		{
			"do object body consumed before next statement",
			`if (a) do x = { b: 1 } while (c); (y = 2); var z = 3;`,
			[]string{`if (a) do x = { b: 1 } while (c);`, `(y = 2);`, `var z = 3;`},
		},
		{
			"labeled block inside if does not swallow next statement",
			`if (a) L: { b(); } (x = 1); var y = 2;`,
			[]string{`if (a) L: { b(); }`, `(x = 1);`, `var y = 2;`},
		},
		{
			"top-level labeled block does not swallow next statement",
			`L: { b(); } (x = 1); var y = 2;`,
			[]string{`L: { b(); }`, `(x = 1);`, `var y = 2;`},
		},
		{
			"async function declaration does not swallow next statement",
			`async function f(){} var y=1;`,
			[]string{`async function f(){}`, `var y=1;`},
		},
		{
			"labeled async function declaration does not swallow next statement",
			`L: async function f(){} var y=1;`,
			[]string{`L: async function f(){}`, `var y=1;`},
		},
		{
			"else labeled block does not swallow next statement",
			`if (a) { b(); } else L: { c(); } (x = 1); var y = 2;`,
			[]string{`if (a) { b(); } else L: { c(); }`, `(x = 1);`, `var y = 2;`},
		},
		{
			"switch in unbraced if does not swallow next statement",
			`if(a) switch(v){case 1:b()}(x=1); var y=1;`,
			[]string{`if(a) switch(v){case 1:b()}`, `(x=1);`, `var y=1;`},
		},
		{
			"template statement keeps opening backtick",
			"`p${b}q`; var y=1;",
			[]string{"`p${b}q`;", `var y=1;`},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src, stmts := parseBodyStatements(t, tc.body)
			if len(stmts) != len(tc.texts) {
				t.Fatalf("statements = %d, want %d: %#v", len(stmts), len(tc.texts), stmts)
			}
			for i, want := range tc.texts {
				got := strings.TrimSpace(string(src[stmts[i].start:stmts[i].end]))
				if got != want {
					t.Fatalf("stmt %d = %q, want %q", i, got, want)
				}
			}
		})
	}
}

func TestTemplateCommaDoesNotBecomeDeclarator(t *testing.T) {
	src := []byte("var _yt_player={};(function(g){var x=`${a(),dep}`; var y=1;})(_yt_player);")
	start, end, ok := findPlayerBody(src)
	if !ok {
		t.Fatal("body not recognized")
	}
	ts := &tokStream{lex: newJSLexer(src, start, end)}
	first := ts.next()
	stmt, keys := parseTopLevelStatement(ts, src, first)
	if len(keys) != 1 || keys[0] != "x" {
		t.Fatalf("keys = %v", keys)
	}
	if text := strings.TrimSpace(string(src[stmt.start:stmt.end])); text != "var x=`${a(),dep}`;" {
		t.Fatalf("statement = %q", text)
	}
}

func TestOptionalChainLexingEdges(t *testing.T) {
	src := []byte(`a?.5:1`)
	lex := newJSLexer(src, 0, len(src))
	want := []string{"a", "?", ".5", ":", "1"}
	for _, expected := range want {
		tok := lex.next()
		if got := string(src[tok.start:tok.end]); got != expected {
			t.Fatalf("token = %q, want %q (kind=%d)", got, expected, tok.kind)
		}
	}
	if tok := lex.next(); tok.kind != tokEOF {
		t.Fatalf("unexpected trailing token %q", src[tok.start:tok.end])
	}

	refs, members := analyzeSpan([]byte(`var x=g?.foo;`), jsStmt{start: 0, end: len(`var x=g?.foo;`)})
	if _, ok := members["g.foo"]; !ok {
		t.Fatalf("missing optional member in %v", members)
	}
	if _, ok := refs["foo"]; ok {
		t.Fatalf("property foo recorded as ref: %v", refs)
	}
}

func TestSwitchWordLexerContext(t *testing.T) {
	src := []byte("class C { switch\n function() {} }")
	lex := newJSLexer(src, 0, len(src))
	var closeKinds []uint8
	for {
		tok := lex.next()
		if tok.kind == tokEOF {
			break
		}
		if tok.kind == tokPunct && tok.end-tok.start == 1 && src[tok.start] == '}' {
			closeKinds = append(closeKinds, tok.braceKind)
		}
	}
	if len(closeKinds) != 2 || closeKinds[0] != 2 || closeKinds[1] != 3 {
		t.Fatalf("brace kinds = %v, want [2 3]", closeKinds)
	}
}

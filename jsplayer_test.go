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
	} {
		t.Run(tc.name, func(t *testing.T) {
			refs, _ := analyzeSpan([]byte(tc.code), jsStmt{start: 0, end: len(tc.code)})
			for _, want := range tc.want {
				if _, ok := refs[want]; !ok {
					t.Fatalf("missing ref %q in %v", want, refs)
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

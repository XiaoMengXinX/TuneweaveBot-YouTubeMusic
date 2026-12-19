package main

import (
	"bytes"
	"fmt"
	"sort"
	"strings"
)

type jsTokKind uint8

const (
	tokEOF jsTokKind = iota
	tokIdent
	tokNumber
	tokString
	tokRegex
	tokPunct
	tokTemplateHead
	tokTemplateMiddle
	tokTemplateTail
)

type jsTok struct {
	kind       jsTokKind
	start, end int
	rawChar    byte
	braceKind  uint8
}

type jsTemplateState struct {
	inExpr     bool
	braceDepth int
}

type classState struct {
	parenDepth    int
	bracketDepth  int
	braceDepth    int
	templateDepth int
	justClass     bool
}

type caseState struct {
	parenDepth   int
	bracketDepth int
	braceDepth   int
	ternary      int
}

type jsLexer struct {
	src              []byte
	pos              int
	end              int
	regexOK          bool
	controlWord      bool
	switchWord       bool
	pendingFunction  bool
	blockIntro       bool
	prevDot          bool
	lastParenKind    uint8
	parenKinds       []uint8
	parenBraceDepths []int
	braceKinds       []uint8
	templates        []jsTemplateState
	stmtBoundary     bool
	bracketDepth     int
	classStack       []classState
	pendingLabel     bool
	caseStack        []caseState
	pendingArrow     bool
}

func newJSLexer(src []byte, start, end int) *jsLexer {
	return &jsLexer{src: src, pos: start, end: end, regexOK: true, stmtBoundary: true}
}

func (l *jsLexer) resetContext() {
	l.controlWord = false
	l.switchWord = false
	l.pendingFunction = false
	l.blockIntro = false
}

func (l *jsLexer) atClassDepth() bool {
	if len(l.classStack) == 0 {
		return false
	}
	top := l.classStack[len(l.classStack)-1]
	return len(l.parenKinds) == top.parenDepth && l.bracketDepth == top.bracketDepth &&
		len(l.braceKinds) == top.braceDepth && len(l.templates) == top.templateDepth
}

func (l *jsLexer) popClassIfAtDepth() {
	for len(l.classStack) > 0 && l.atClassDepth() {
		l.classStack = l.classStack[:len(l.classStack)-1]
	}
}

func (l *jsLexer) atCaseDepth() bool {
	if len(l.caseStack) == 0 {
		return false
	}
	top := l.caseStack[len(l.caseStack)-1]
	return len(l.parenKinds) == top.parenDepth && l.bracketDepth == top.bracketDepth && len(l.braceKinds) == top.braceDepth
}

func (l *jsLexer) scanTemplateChunk(start int, head bool) jsTok {
	l.stmtBoundary = false
	for l.pos < l.end {
		c := l.src[l.pos]
		if c == '\\' {
			l.pos += 2
			continue
		}
		if c == '`' {
			l.pos++
			if n := len(l.templates); n > 0 {
				l.templates = l.templates[:n-1]
			}
			l.regexOK = false
			l.prevDot = false
			l.lastParenKind = 0
			l.resetContext()
			kind := tokTemplateTail
			if head {
				kind = tokString
			}
			return jsTok{kind: kind, start: start, end: l.pos}
		}
		if c == '$' && l.pos+1 < l.end && l.src[l.pos+1] == '{' {
			l.pos += 2
			if n := len(l.templates); n > 0 {
				top := &l.templates[n-1]
				top.inExpr = true
				top.braceDepth = 0
			}
			l.regexOK = true
			l.prevDot = false
			l.lastParenKind = 0
			l.resetContext()
			kind := tokTemplateMiddle
			if head {
				kind = tokTemplateHead
			}
			return jsTok{kind: kind, start: start, end: l.pos}
		}
		l.pos++
	}
	if l.pos > l.end {
		l.pos = l.end
	}
	if n := len(l.templates); n > 0 {
		l.templates = l.templates[:n-1]
	}
	l.regexOK = false
	l.prevDot = false
	l.lastParenKind = 0
	l.resetContext()
	kind := tokTemplateTail
	if head {
		kind = tokString
	}
	return jsTok{kind: kind, start: start, end: l.pos}
}

func (l *jsLexer) next() jsTok {
	for l.pos < l.end {
		c := l.src[l.pos]
		if c <= ' ' {
			l.pos++
			continue
		}
		if c == '/' && l.pos+1 < l.end {
			if l.src[l.pos+1] == '/' {
				l.pos += 2
				for l.pos < l.end && l.src[l.pos] != '\n' && l.src[l.pos] != '\r' {
					l.pos++
				}
				continue
			}
			if l.src[l.pos+1] == '*' {
				l.pos += 2
				for l.pos+1 < l.end && !(l.src[l.pos] == '*' && l.src[l.pos+1] == '/') {
					l.pos++
				}
				if l.pos+1 < l.end {
					l.pos += 2
				} else {
					l.pos = l.end
				}
				continue
			}
		}
		break
	}
	if l.pos >= l.end {
		return jsTok{kind: tokEOF, start: l.end, end: l.end}
	}
	start := l.pos
	c := l.src[l.pos]
	if len(l.classStack) > 0 && l.classStack[len(l.classStack)-1].justClass && c != '(' && c != '{' {
		l.classStack[len(l.classStack)-1].justClass = false
	}
	wasStmtBoundary := l.stmtBoundary
	wasPendingLabel := l.pendingLabel
	arrowPending := l.pendingArrow
	switchPending := l.switchWord
	l.stmtBoundary = false
	l.pendingLabel = false
	l.pendingArrow = false
	l.switchWord = false
	if isJSIdentStart(c) {
		wasDot := l.prevDot
		l.prevDot = false
		l.pos++
		for l.pos < l.end && isJSIdentPart(l.src[l.pos]) {
			l.pos++
		}
		word := l.src[start:l.pos]
		l.regexOK = identAllowsRegex(word)
		l.lastParenKind = 0
		if wasDot {
			l.regexOK = false
			l.resetContext()
			return jsTok{kind: tokIdent, start: start, end: l.pos}
		}
		if l.pendingFunction {
			l.controlWord = false
			l.blockIntro = false
			return jsTok{kind: tokIdent, start: start, end: l.pos}
		}
		switch {
		case bytes.Equal(word, []byte("function")):
			l.pendingFunction = true
			l.controlWord = false
			l.blockIntro = false
		case bytes.Equal(word, []byte("class")):
			l.classStack = append(l.classStack, classState{
				parenDepth: len(l.parenKinds), bracketDepth: l.bracketDepth, braceDepth: len(l.braceKinds),
				templateDepth: len(l.templates), justClass: true,
			})
			l.pendingFunction = false
			l.controlWord = false
			l.blockIntro = false
		case bytes.Equal(word, []byte("if")) || bytes.Equal(word, []byte("for")) ||
			bytes.Equal(word, []byte("while")) || bytes.Equal(word, []byte("with")):
			l.controlWord = true
			l.blockIntro = false
		case bytes.Equal(word, []byte("switch")):
			l.switchWord = true
			l.controlWord = false
			l.blockIntro = false
		case bytes.Equal(word, []byte("catch")):
			l.controlWord = true
			l.blockIntro = true
		case bytes.Equal(word, []byte("else")) || bytes.Equal(word, []byte("try")) ||
			bytes.Equal(word, []byte("finally")) || bytes.Equal(word, []byte("do")):
			l.blockIntro = true
			l.controlWord = false
		default:
			l.resetContext()
		}
		if bytes.Equal(word, []byte("else")) || bytes.Equal(word, []byte("do")) {
			l.stmtBoundary = true
		}
		if bytes.Equal(word, []byte("case")) && len(l.braceKinds) > 0 && l.braceKinds[len(l.braceKinds)-1] == 5 {
			l.caseStack = append(l.caseStack, caseState{
				parenDepth: len(l.parenKinds), bracketDepth: l.bracketDepth, braceDepth: len(l.braceKinds),
			})
		}
		if bytes.Equal(word, []byte("default")) && len(l.braceKinds) > 0 && l.braceKinds[len(l.braceKinds)-1] == 5 {
			l.pendingLabel = true
		} else {
			l.pendingLabel = wasStmtBoundary
		}
		return jsTok{kind: tokIdent, start: start, end: l.pos}
	}
	if isDigit(c) || (c == '.' && l.pos+1 < l.end && isDigit(l.src[l.pos+1])) {
		l.pos++
		for l.pos < l.end {
			ch := l.src[l.pos]
			if isDigit(ch) || isASCIIAlpha(ch) || ch == '_' || ch == '.' {
				l.pos++
				continue
			}
			break
		}
		l.regexOK = false
		l.prevDot = false
		l.lastParenKind = 0
		l.resetContext()
		return jsTok{kind: tokNumber, start: start, end: l.pos}
	}
	if c == '\'' || c == '"' {
		l.pos++
		for l.pos < l.end {
			ch := l.src[l.pos]
			l.pos++
			if ch == '\\' && l.pos < l.end {
				l.pos++
				continue
			}
			if ch == c {
				break
			}
		}
		l.regexOK = false
		l.prevDot = false
		l.lastParenKind = 0
		l.resetContext()
		return jsTok{kind: tokString, start: start, end: l.pos}
	}
	if c == '`' {
		l.pos++
		l.templates = append(l.templates, jsTemplateState{})
		l.lastParenKind = 0
		l.prevDot = false
		l.resetContext()
		return l.scanTemplateChunk(start, true)
	}
	if c == '/' && l.regexOK {
		l.pos++
		inClass := false
		for l.pos < l.end {
			ch := l.src[l.pos]
			l.pos++
			if ch == '\\' && l.pos < l.end {
				l.pos++
				continue
			}
			if ch == '[' {
				inClass = true
			} else if ch == ']' {
				inClass = false
			} else if ch == '/' && !inClass {
				break
			}
		}
		for l.pos < l.end && isJSIdentPart(l.src[l.pos]) {
			l.pos++
		}
		l.regexOK = false
		l.prevDot = false
		l.lastParenKind = 0
		l.resetContext()
		return jsTok{kind: tokRegex, start: start, end: l.pos}
	}
	if c == '}' {
		if n := len(l.templates); n > 0 && l.templates[n-1].inExpr && l.templates[n-1].braceDepth == 0 {
			chunkStart := l.pos
			l.pos++
			l.templates[n-1].inExpr = false
			l.lastParenKind = 0
			l.prevDot = false
			l.resetContext()
			return l.scanTemplateChunk(chunkStart, false)
		}
	}
	length := 1
	if c == '.' && l.pos+2 < l.end && l.src[l.pos+1] == '.' && l.src[l.pos+2] == '.' {
		length = 3
	} else if c == '>' {
		if l.pos+3 < l.end && string(l.src[l.pos:l.pos+4]) == ">>>=" {
			length = 4
		} else if l.pos+2 < l.end && string(l.src[l.pos:l.pos+3]) == ">>>" {
			length = 3
		} else if l.pos+2 < l.end && string(l.src[l.pos:l.pos+3]) == ">>=" {
			length = 3
		} else if l.pos+1 < l.end && (l.src[l.pos+1] == '>' || l.src[l.pos+1] == '=') {
			length = 2
		}
	} else if c == '<' {
		if l.pos+2 < l.end && string(l.src[l.pos:l.pos+3]) == "<<=" {
			length = 3
		} else if l.pos+1 < l.end && (l.src[l.pos+1] == '<' || l.src[l.pos+1] == '=') {
			length = 2
		}
	} else if c == '=' {
		if l.pos+2 < l.end && string(l.src[l.pos:l.pos+3]) == "===" {
			length = 3
		} else if l.pos+1 < l.end && (l.src[l.pos+1] == '=' || l.src[l.pos+1] == '>') {
			length = 2
		}
	} else if c == '!' {
		if l.pos+2 < l.end && string(l.src[l.pos:l.pos+3]) == "!==" {
			length = 3
		} else if l.pos+1 < l.end && l.src[l.pos+1] == '=' {
			length = 2
		}
	} else if c == '+' || c == '-' {
		if l.pos+1 < l.end && (l.src[l.pos+1] == c || l.src[l.pos+1] == '=') {
			length = 2
		}
	} else if c == '*' {
		if l.pos+2 < l.end && string(l.src[l.pos:l.pos+3]) == "**=" {
			length = 3
		} else if l.pos+1 < l.end && (l.src[l.pos+1] == '*' || l.src[l.pos+1] == '=') {
			length = 2
		}
	} else if c == '/' || c == '%' || c == '&' || c == '|' || c == '^' || c == '?' {
		if l.pos+1 < l.end && (l.src[l.pos+1] == '=' || ((c == '&' || c == '|' || c == '?' || c == '/') && l.src[l.pos+1] == c)) {
			length = 2
		} else if c == '?' && l.pos+1 < l.end && l.src[l.pos+1] == '.' && !(l.pos+2 < l.end && isDigit(l.src[l.pos+2])) {
			length = 2
		}
	}
	l.pos += length
	op := l.src[start:l.pos]
	tok := jsTok{kind: tokPunct, start: start, end: l.pos}
	l.prevDot = string(op) == "." || string(op) == "?."
	if len(op) == 1 {
		switch op[0] {
		case '(':
			if len(l.classStack) > 0 && l.classStack[len(l.classStack)-1].justClass {
				l.classStack = l.classStack[:len(l.classStack)-1]
			}
			kind := uint8(0)
			if switchPending {
				kind = 3
			} else if l.controlWord {
				kind = 1
			} else if l.pendingFunction {
				kind = 2
			} else if len(l.braceKinds) > 0 && (l.braceKinds[len(l.braceKinds)-1] == 3 || l.braceKinds[len(l.braceKinds)-1] == 0) {
				kind = 4
			}
			l.parenKinds = append(l.parenKinds, kind)
			l.parenBraceDepths = append(l.parenBraceDepths, len(l.braceKinds))
			l.lastParenKind = 0
			l.regexOK = true
			l.resetContext()
		case ')':
			kind := uint8(0)
			if n := len(l.parenKinds); n > 0 {
				kind = l.parenKinds[n-1]
				l.parenKinds = l.parenKinds[:n-1]
				l.parenBraceDepths = l.parenBraceDepths[:n-1]
			}
			l.lastParenKind = kind
			l.regexOK = kind == 1
			l.stmtBoundary = kind == 1
			l.resetContext()
		case '[':
			l.bracketDepth++
			l.regexOK = true
			l.lastParenKind = 0
			l.resetContext()
		case ']':
			if l.bracketDepth > 0 {
				l.bracketDepth--
			}
			l.regexOK = false
			l.lastParenKind = 0
			l.resetContext()
		case '{':
			kind := uint8(0)
			if arrowPending || l.lastParenKind == 2 {
				kind = 2
			} else if len(l.classStack) > 0 && l.atClassDepth() {
				kind = 3
				l.classStack = l.classStack[:len(l.classStack)-1]
			} else if l.lastParenKind == 3 {
				kind = 5
			} else if l.lastParenKind == 4 {
				kind = 1
			} else if l.lastParenKind == 1 || l.blockIntro || wasStmtBoundary {
				kind = 1
			}
			l.braceKinds = append(l.braceKinds, kind)
			if n := len(l.templates); n > 0 && l.templates[n-1].inExpr {
				l.templates[n-1].braceDepth++
			}
			l.lastParenKind = 0
			l.regexOK = true
			l.stmtBoundary = kind != 0
			l.resetContext()
		case '}':
			kind := uint8(0)
			if n := len(l.braceKinds); n > 0 {
				kind = l.braceKinds[n-1]
				l.braceKinds = l.braceKinds[:n-1]
			}
			if n := len(l.templates); n > 0 && l.templates[n-1].inExpr && l.templates[n-1].braceDepth > 0 {
				l.templates[n-1].braceDepth--
			}
			tok.braceKind = kind
			l.regexOK = kind != 0
			l.lastParenKind = 0
			l.stmtBoundary = kind != 0
			for len(l.classStack) > 0 && len(l.braceKinds) < l.classStack[len(l.classStack)-1].braceDepth {
				l.classStack = l.classStack[:len(l.classStack)-1]
			}
			for len(l.caseStack) > 0 && len(l.braceKinds) < l.caseStack[len(l.caseStack)-1].braceDepth {
				l.caseStack = l.caseStack[:len(l.caseStack)-1]
			}
			l.resetContext()
		case ':':
			colonStartsStatement := wasPendingLabel
			if len(l.caseStack) > 0 && l.atCaseDepth() {
				top := &l.caseStack[len(l.caseStack)-1]
				if top.ternary > 0 {
					top.ternary--
				} else {
					colonStartsStatement = true
					l.caseStack = l.caseStack[:len(l.caseStack)-1]
				}
			}
			l.stmtBoundary = colonStartsStatement
			l.regexOK = true
			l.lastParenKind = 0
			l.popClassIfAtDepth()
			l.resetContext()
		case ';':
			inHeader := len(l.parenKinds) > 0 && l.parenKinds[len(l.parenKinds)-1] == 1 &&
				len(l.braceKinds) == l.parenBraceDepths[len(l.parenBraceDepths)-1]
			l.stmtBoundary = !inHeader
			l.regexOK = true
			l.lastParenKind = 0
			l.popClassIfAtDepth()
			if len(l.caseStack) > 0 && l.atCaseDepth() {
				l.caseStack = l.caseStack[:len(l.caseStack)-1]
			}
			l.resetContext()
		default:
			l.regexOK = true
			l.lastParenKind = 0
			if string(op) == "=" || op[0] == ',' {
				l.popClassIfAtDepth()
			}
			if string(op) == "?" && len(l.caseStack) > 0 && l.atCaseDepth() {
				l.caseStack[len(l.caseStack)-1].ternary++
			}
			if op[0] == '*' && l.pendingFunction {
				l.controlWord = false
				l.blockIntro = false
			} else {
				l.resetContext()
			}
		}
	} else {
		l.regexOK = string(op) != "++" && string(op) != "--"
		l.lastParenKind = 0
		if string(op) == "=>" {
			l.pendingArrow = true
		}
		l.resetContext()
	}
	return tok
}

func isJSIdentStart(c byte) bool {
	return c == '$' || c == '_' || isASCIIAlpha(c) || c >= 0x80
}
func isJSIdentPart(c byte) bool {
	return isJSIdentStart(c) || isDigit(c)
}
func isASCIIAlpha(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
func isDigit(c byte) bool      { return c >= '0' && c <= '9' }

func identAllowsRegex(b []byte) bool {
	switch len(b) {
	case 2:
		return bytes.Equal(b, []byte("do")) || bytes.Equal(b, []byte("in")) || bytes.Equal(b, []byte("of"))
	case 3:
		return bytes.Equal(b, []byte("new"))
	case 4:
		return bytes.Equal(b, []byte("case")) || bytes.Equal(b, []byte("else")) || bytes.Equal(b, []byte("void"))
	case 5:
		return bytes.Equal(b, []byte("throw")) || bytes.Equal(b, []byte("yield")) || bytes.Equal(b, []byte("await"))
	case 6:
		return bytes.Equal(b, []byte("return")) || bytes.Equal(b, []byte("delete")) || bytes.Equal(b, []byte("typeof"))
	case 10:
		return bytes.Equal(b, []byte("instanceof"))
	}
	return false
}

func tokWord(src []byte, t jsTok, word string) bool {
	return t.kind == tokIdent && string(src[t.start:t.end]) == word
}

func tokIsPunct(src []byte, t jsTok, p string) bool {
	return t.kind == tokPunct && string(src[t.start:t.end]) == p
}

func tokPunctChar(src []byte, t jsTok, c byte) bool {
	return t.kind == tokPunct && t.end-t.start == 1 && src[t.start] == c
}

type tokStream struct {
	lex *jsLexer
	buf []jsTok
}

func (s *tokStream) next() jsTok {
	if len(s.buf) > 0 {
		t := s.buf[0]
		s.buf = s.buf[1:]
		return t
	}
	return s.lex.next()
}
func (s *tokStream) peek() jsTok {
	if len(s.buf) == 0 {
		s.buf = append(s.buf, s.lex.next())
	}
	return s.buf[0]
}
func (s *tokStream) peek2() jsTok {
	for len(s.buf) < 2 {
		s.buf = append(s.buf, s.lex.next())
	}
	return s.buf[1]
}

type jsStmtKind uint8

const (
	jsStmtOther jsStmtKind = iota
	jsStmtVar
	jsStmtAssign
	jsStmtCompound
)

type jsStmt struct {
	start, end  int
	kind        jsStmtKind
	eqStart     int
	rhsFunction bool
}

func isOpener(src []byte, t jsTok) bool {
	return t.kind == tokPunct && t.end-t.start == 1 && (src[t.start] == '(' || src[t.start] == '[' || src[t.start] == '{')
}
func isCloser(src []byte, t jsTok) bool {
	return t.kind == tokPunct && t.end-t.start == 1 && (src[t.start] == ')' || src[t.start] == ']' || src[t.start] == '}')
}
func adjustDepth(src []byte, t jsTok, depth int) int {
	if t.kind == tokTemplateHead {
		return depth + 1
	}
	if t.kind == tokTemplateTail && depth > 0 {
		return depth - 1
	}
	if isOpener(src, t) {
		return depth + 1
	}
	if isCloser(src, t) && depth > 0 {
		return depth - 1
	}
	return depth
}

func consumeSimpleRest(ts *tokStream, src []byte, lastEnd int, stmt *jsStmt) {
	stmt.end = lastEnd
	depth := 0
	for {
		t := ts.next()
		if t.kind == tokEOF {
			stmt.end = lastEnd
			return
		}
		if tokPunctChar(src, t, ';') && depth == 0 {
			stmt.end = t.end
			return
		}
		depth = adjustDepth(src, t, depth)
		lastEnd = t.end
		stmt.end = lastEnd
	}
}

func braceContinuesExpression(src []byte, t jsTok) bool {
	if t.kind != tokPunct {
		return false
	}
	if t.end-t.start != 1 {
		op := src[t.start:t.end]
		return !bytes.Equal(op, []byte("++")) && !bytes.Equal(op, []byte("--")) && !bytes.Equal(op, []byte("..."))
	}
	switch src[t.start] {
	case ';', ',', '.', '(', '[', '?', ':', '+', '-', '*', '/', '%', '&', '|', '^', '=', '<', '>':
		return true
	}
	return false
}

func consumeParenGroup(ts *tokStream, src []byte, stmt *jsStmt) bool {
	open := ts.next()
	if open.kind == tokEOF {
		stmt.end = open.end
		return false
	}
	stmt.end = open.end
	if !tokIsPunct(src, open, "(") {
		return false
	}
	depth := 1
	for depth > 0 {
		t := ts.next()
		if t.kind == tokEOF {
			return false
		}
		if tokPunctChar(src, t, '(') {
			depth++
		} else if tokPunctChar(src, t, ')') {
			depth--
		}
		stmt.end = t.end
	}
	return true
}

func consumeCompoundRest(ts *tokStream, src []byte, lastEnd int, stmt *jsStmt, root string) {
	depth := 0
	if root == "{" {
		depth = 1
	}
	stmt.end = lastEnd
	doWhileConsumed := false
	finished := false
	pendingDo := 0
	allowExpressionTail := root != "function" && root != "class" && root != "try" && root != "switch" && root != "{"
	var prev jsTok
	consumeDoWhile := func() bool {
		t := ts.peek()
		if !tokWord(src, t, "while") {
			return false
		}
		ts.next()
		stmt.end = t.end
		consumeParenGroup(ts, src, stmt)
		if next := ts.peek(); tokPunctChar(src, next, ';') {
			ts.next()
			stmt.end = next.end
		}
		return true
	}
	continueAfter := func() (bool, bool) {
		t := ts.peek()
		if t.kind == tokEOF {
			return false, false
		}
		consumed := false
		for pendingDo > 0 && tokWord(src, t, "while") {
			if !consumeDoWhile() {
				break
			}
			consumed = true
			pendingDo--
			t = ts.peek()
			if t.kind == tokEOF {
				break
			}
		}
		if root == "do" && !doWhileConsumed && tokWord(src, t, "while") {
			consumeDoWhile()
			doWhileConsumed = true
			finished = true
			return true, true
		}
		if tokWord(src, t, "else") || tokWord(src, t, "catch") || tokWord(src, t, "finally") {
			ts.next()
			stmt.end = t.end
			return true, true
		}
		return false, consumed
	}
	for {
		t := ts.next()
		if t.kind == tokEOF {
			stmt.end = lastEnd
			return
		}
		prevDot := tokIsPunct(src, prev, ".") || tokIsPunct(src, prev, "?.")
		if depth == 0 && tokWord(src, t, "do") && !prevDot {
			pendingDo++
		}
		if tokPunctChar(src, t, ';') && depth == 0 {
			stmt.end = t.end
			if continued, _ := continueAfter(); continued {
				lastEnd = stmt.end
				prev = t
				if finished {
					return
				}
				continue
			}
			return
		}
		wasCloseBrace := tokPunctChar(src, t, '}')
		depth = adjustDepth(src, t, depth)
		lastEnd = t.end
		stmt.end = lastEnd
		if wasCloseBrace && depth == 0 {
			continued, consumed := continueAfter()
			if continued {
				lastEnd = stmt.end
				prev = t
				if finished {
					return
				}
				continue
			}
			if consumed {
				return
			}
			if allowExpressionTail && t.braceKind != 1 && t.braceKind != 5 && braceContinuesExpression(src, ts.peek()) {
				prev = t
				continue
			}
			return
		}
		prev = t
	}
}

func consumeBracket(ts *tokStream, src []byte, lastEnd int) (int, bool) {
	depth := 1
	for depth > 0 {
		t := ts.next()
		if t.kind == tokEOF {
			return lastEnd, false
		}
		if tokPunctChar(src, t, '[') {
			depth++
		} else if tokPunctChar(src, t, ']') {
			depth--
		}
		lastEnd = t.end
	}
	return lastEnd, true
}

func parseTopLevelStatement(ts *tokStream, src []byte, first jsTok) (jsStmt, []string) {
	stmt := jsStmt{start: first.start, end: first.end, kind: jsStmtOther}
	var keys []string
	if tokPunctChar(src, first, ';') {
		stmt.end = first.end
		return stmt, keys
	}
	if tokPunctChar(src, first, '{') {
		stmt.kind = jsStmtCompound
		consumeCompoundRest(ts, src, first.end, &stmt, "{")
		return stmt, keys
	}
	if first.kind == tokIdent {
		word := string(src[first.start:first.end])
		if word == "async" && tokWord(src, ts.peek(), "function") {
			fn := ts.next()
			stmt.kind = jsStmtCompound
			consumeCompoundRest(ts, src, fn.end, &stmt, "function")
			return stmt, keys
		}
		switch word {
		case "var", "let", "const":
			stmt.kind = jsStmtVar
			expectName := true
			depth := 0
			lastEnd := first.end
			for {
				t := ts.next()
				if t.kind == tokEOF {
					stmt.end = lastEnd
					return stmt, keys
				}
				if tokPunctChar(src, t, ';') && depth == 0 {
					stmt.end = t.end
					return stmt, keys
				}
				if depth == 0 && tokPunctChar(src, t, ',') {
					expectName = true
					lastEnd = t.end
					continue
				}
				if depth == 0 && expectName && t.kind == tokIdent {
					keys = append(keys, string(src[t.start:t.end]))
					expectName = false
					lastEnd = t.end
					continue
				}
				depth = adjustDepth(src, t, depth)
				if depth == 0 && tokPunctChar(src, t, '=') {
					expectName = false
				}
				lastEnd = t.end
			}
		case "function", "class", "if", "for", "while", "do", "try", "switch", "with":
			stmt.kind = jsStmtCompound
			consumeCompoundRest(ts, src, first.end, &stmt, word)
			return stmt, keys
		}
	}
	if first.kind != tokIdent {
		consumeSimpleRest(ts, src, first.end, &stmt)
		return stmt, keys
	}
	// identifier at the statement start: assignment path, label, or other expression
	path := string(src[first.start:first.end])
	lastEnd := first.end
	for {
		t := ts.peek()
		if t.kind == tokEOF {
			stmt.end = lastEnd
			return stmt, keys
		}
		if t.kind == tokPunct {
			if tokPunctChar(src, t, '.') {
				ts.next()
				lastEnd = t.end
				id := ts.peek()
				if id.kind == tokIdent {
					ts.next()
					lastEnd = id.end
					path += "." + string(src[id.start:id.end])
					continue
				}
				consumeSimpleRest(ts, src, lastEnd, &stmt)
				return stmt, nil
			}
			if tokPunctChar(src, t, '[') {
				ts.next()
				var ok bool
				lastEnd, ok = consumeBracket(ts, src, t.end)
				if !ok {
					stmt.end = lastEnd
					return stmt, nil
				}
				continue
			}
			if tokPunctChar(src, t, '=') {
				ts.next()
				lastEnd = t.end
				stmt.kind = jsStmtAssign
				stmt.eqStart = t.start
				keys = []string{path}
				next := ts.peek()
				stmt.rhsFunction = tokWord(src, next, "function")
				consumeSimpleRest(ts, src, lastEnd, &stmt)
				return stmt, keys
			}
			if tokPunctChar(src, t, ':') {
				ts.next()
				lastEnd = t.end
				stmt.kind = jsStmtCompound
				root := ""
				for {
					next := ts.peek()
					if next.kind == tokIdent {
						word := string(src[next.start:next.end])
						if word == "async" && tokWord(src, ts.peek2(), "function") {
							ts.next()
							fn := ts.next()
							lastEnd = fn.end
							stmt.end = lastEnd
							root = "function"
							break
						}
						switch word {
						case "if", "for", "while", "do", "try", "switch", "with", "function", "class":
							root = word
							kw := ts.next()
							lastEnd = kw.end
							stmt.end = lastEnd
						default:
							if !tokPunctChar(src, ts.peek2(), ':') {
								goto labelsDone
							}
							ts.next()
							colon := ts.next()
							lastEnd = colon.end
							stmt.end = lastEnd
							continue
						}
					} else if tokPunctChar(src, next, '{') {
						root = "{"
						kw := ts.next()
						lastEnd = kw.end
						stmt.end = lastEnd
					}
					break
				}
			labelsDone:
				consumeCompoundRest(ts, src, lastEnd, &stmt, root)
				return stmt, nil
			}
		}
		consumeSimpleRest(ts, src, lastEnd, &stmt)
		return stmt, nil
	}
}

func findPlayerBody(src []byte) (int, int, bool) {
	ts := &tokStream{lex: newJSLexer(src, 0, len(src))}
	var prev jsTok
	for {
		t := ts.next()
		if t.kind == tokEOF {
			return 0, 0, false
		}
		if tokWord(src, t, "function") && tokIsPunct(src, prev, "(") {
			open := ts.next()
			if open.kind == tokIdent {
				open = ts.next()
			}
			if !tokIsPunct(src, open, "(") {
				prev = open
				continue
			}
			depth := 1
			for depth > 0 {
				p := ts.next()
				if p.kind == tokEOF {
					return 0, 0, false
				}
				depth = adjustDepth(src, p, depth)
			}
			body := ts.next()
			if !tokIsPunct(src, body, "{") {
				prev = body
				continue
			}
			start := body.end
			brace := 1
			var closeBrace jsTok
			for brace > 0 {
				p := ts.next()
				if p.kind == tokEOF {
					return 0, 0, false
				}
				if tokPunctChar(src, p, '{') {
					brace++
				} else if tokPunctChar(src, p, '}') {
					brace--
					if brace == 0 {
						closeBrace = p
					}
				}
			}
			// 只选调用参数为 _yt_player 的顶层 IIFE，跳过前置的具名辅助函数或其他 IIFE。
			if !tokIsPunct(src, ts.peek(), ")") {
				prev = closeBrace
				continue
			}
			closeCall := ts.next()
			if !tokIsPunct(src, ts.peek(), "(") {
				prev = closeCall
				continue
			}
			openArgs := ts.next()
			if !tokWord(src, ts.peek(), "_yt_player") {
				prev = openArgs
				continue
			}
			ts.next()
			return start, closeBrace.start, true
		}
		prev = t
	}
}

func tokStringValue(src []byte, t jsTok) (string, bool) {
	if t.kind != tokString || t.end-t.start < 2 {
		return "", false
	}
	q := src[t.start]
	if (q != '\'' && q != '"') || src[t.end-1] != q {
		return "", false
	}
	raw := src[t.start+1 : t.end-1]
	if bytes.IndexByte(raw, '\\') >= 0 {
		return "", false
	}
	return string(raw), true
}

func isPunctTok(src []byte, t jsTok, p byte) bool {
	return t.kind == tokPunct && t.end-t.start == 1 && src[t.start] == p
}

func hasDirectAlrYesCall(src []byte, stmt jsStmt) bool {
	if !bytes.Contains(src[stmt.start:stmt.end], []byte("alr")) {
		return false
	}
	ts := &tokStream{lex: newJSLexer(src, stmt.start, stmt.end)}
	var toks []jsTok
	for {
		t := ts.next()
		if t.kind == tokEOF {
			break
		}
		toks = append(toks, t)
	}
	// locate the function body of `candidate = function(...) { ... }`
	fnPos := -1
	for i := 0; i < len(toks); i++ {
		if tokWord(src, toks[i], "function") {
			fnPos = i
			break
		}
	}
	if fnPos < 0 {
		return false
	}
	i := fnPos + 1
	if i < len(toks) && toks[i].kind == tokIdent && !isKeywordWord(src, toks[i]) {
		i++
	}
	if i >= len(toks) || !isPunctTok(src, toks[i], '(') {
		return false
	}
	paren := 0
	for i < len(toks) {
		if isPunctTok(src, toks[i], '(') {
			paren++
		} else if isPunctTok(src, toks[i], ')') {
			paren--
			if paren == 0 {
				i++
				break
			}
		}
		i++
	}
	if i >= len(toks) || !isPunctTok(src, toks[i], '{') {
		return false
	}
	bodyStart := i + 1
	i = bodyStart
	brace, paren, bracket := 0, 0, 0
	stmtStart := true
	for i < len(toks) {
		t := toks[i]
		if brace == 0 && paren == 0 && bracket == 0 {
			if isPunctTok(src, t, ';') {
				stmtStart = true
				i++
				continue
			}
			if isPunctTok(src, t, '{') {
				brace++
				stmtStart = true
				i++
				continue
			}
			if isPunctTok(src, t, '}') {
				return false
			}
			if stmtStart && t.kind == tokIdent && !isKeywordWord(src, t) {
				if matchedAlrYesCall(src, toks, i) {
					return true
				}
				stmtStart = false
			} else if stmtStart {
				stmtStart = false
			}
		}
		switch {
		case isPunctTok(src, t, '{'):
			brace++
		case isPunctTok(src, t, '}'):
			if brace > 0 {
				brace--
				if brace == 0 {
					stmtStart = true
				}
			} else {
				return false
			}
		case brace == 0 && isPunctTok(src, t, '('):
			paren++
		case brace == 0 && isPunctTok(src, t, ')'):
			if paren > 0 {
				paren--
			}
		case brace == 0 && isPunctTok(src, t, '['):
			bracket++
		case brace == 0 && isPunctTok(src, t, ']'):
			if bracket > 0 {
				bracket--
			}
		}
		i++
	}
	return false
}

func matchedAlrYesCall(src []byte, toks []jsTok, i int) bool {
	// IDENT . IDENT ( "alr" , "yes" ) ;?
	if i+7 >= len(toks) {
		return false
	}
	if toks[i].kind != tokIdent || !isPunctTok(src, toks[i+1], '.') || toks[i+2].kind != tokIdent ||
		!isPunctTok(src, toks[i+3], '(') {
		return false
	}
	v1, ok1 := tokStringValue(src, toks[i+4])
	if !ok1 || !isPunctTok(src, toks[i+5], ',') {
		return false
	}
	v2, ok2 := tokStringValue(src, toks[i+6])
	if !ok2 || !isPunctTok(src, toks[i+7], ')') {
		return false
	}
	if v1 != "alr" || v2 != "yes" {
		return false
	}
	if i+8 < len(toks) && !isPunctTok(src, toks[i+8], ';') && !isPunctTok(src, toks[i+8], '}') {
		return false
	}
	return true
}

func isKeywordWord(src []byte, t jsTok) bool {
	switch string(src[t.start:t.end]) {
	case "break", "case", "catch", "class", "const", "continue", "debugger", "default", "delete",
		"do", "else", "export", "extends", "finally", "for", "function", "if", "import", "in",
		"instanceof", "let", "new", "return", "super", "switch", "this", "throw", "try", "typeof",
		"var", "void", "while", "with", "yield", "true", "false", "null":
		return true
	}
	return false
}

func extractPlayerSolver(playerJS []byte) ([]byte, error) {
	bodyStart, bodyEnd, ok := findPlayerBody(playerJS)
	if !ok {
		return nil, fmt.Errorf("播放器脚本结构无法识别")
	}
	ts := &tokStream{lex: newJSLexer(playerJS, bodyStart, bodyEnd)}
	var stmts []jsStmt
	providers := map[string][]int{}
	for {
		first := ts.next()
		if first.kind == tokEOF {
			break
		}
		stmt, keys := parseTopLevelStatement(ts, playerJS, first)
		if stmt.end <= stmt.start {
			continue
		}
		idx := len(stmts)
		stmts = append(stmts, stmt)
		for _, key := range keys {
			providers[key] = append(providers[key], idx)
		}
	}
	needed := map[int]bool{}
	neededKeys := map[string]bool{}
	memberIndex := map[string][]int{}
	addMemberPrefixes := func(key string, idxs []int) {
		if !strings.HasPrefix(key, "g.") {
			return
		}
		for i := 2; i <= len(key); i++ {
			if i == len(key) || key[i] == '.' {
				prefix := key[:i]
				memberIndex[prefix] = append(memberIndex[prefix], idxs...)
			}
		}
	}
	for key, idxs := range providers {
		addMemberPrefixes(key, idxs)
	}
	var addStmt func(int)
	var requireIdent func(string)
	var requireMember func(string)
	addStmt = func(idx int) {
		if idx < 0 || idx >= len(stmts) || needed[idx] {
			return
		}
		needed[idx] = true
		refs, members := analyzeSpan(playerJS, stmts[idx])
		for ref := range refs {
			if _, ok := providers[ref]; ok {
				requireIdent(ref)
			}
		}
		for member := range members {
			if strings.HasPrefix(member, "g.") {
				requireMember(member)
			}
		}
	}
	requireIdent = func(name string) {
		key := "id:" + name
		if neededKeys[key] {
			return
		}
		neededKeys[key] = true
		for _, idx := range providers[name] {
			addStmt(idx)
		}
	}
	requireMember = func(path string) {
		key := "member:" + path
		if neededKeys[key] {
			return
		}
		neededKeys[key] = true
		for _, idx := range memberIndex[path] {
			addStmt(idx)
		}
	}
	for i, stmt := range stmts {
		if stmt.kind == jsStmtCompound {
			addStmt(i)
		}
	}
	for _, name := range []string{"aa", "aaa"} {
		requireIdent(name)
	}
	candidateIdx := -1
	candidateExpr := ""
	for i, stmt := range stmts {
		if stmt.kind != jsStmtAssign || !stmt.rhsFunction {
			continue
		}
		if !hasDirectAlrYesCall(playerJS, stmt) {
			continue
		}
		candidateIdx = i
		candidateExpr = strings.TrimSpace(string(playerJS[stmt.start:stmt.eqStart]))
		break
	}
	if candidateIdx < 0 || candidateExpr == "" {
		return nil, fmt.Errorf("播放器脚本中未找到签名求解入口")
	}
	addStmt(candidateIdx)
	skipWindow := len(stmts) > 0 && isWindowThisStatement(playerJS, stmts[0])
	var indices []int
	for idx := range needed {
		if skipWindow && idx == 0 {
			continue
		}
		indices = append(indices, idx)
	}
	sort.Ints(indices)
	var out bytes.Buffer
	out.WriteString("var _yt_player={};(function(g){\"use strict\";\n")
	for _, idx := range indices {
		stmt := stmts[idx]
		out.Write(playerJS[stmt.start:stmt.end])
		out.WriteString("\n;\n")
	}
	fmt.Fprintf(&out, `globalThis.__YM={solve:function(kind,input){
var cand=%s;
var url=cand("https://youtube.com/watch?v=yt-dlp-wins","s",kind==="sig"?encodeURIComponent(input):void 0);
url.set("n",kind==="n"?input:void 0);
var proto=Object.getPrototypeOf(url);
var keys=Object.keys(proto).concat(Object.getOwnPropertyNames(proto));
for(var i=0;i<keys.length;i++){var key=keys[i];if(key!=="constructor"&&key!=="set"&&key!=="get"&&key!=="clone"&&typeof url[key]==="function"){url[key]();break;}}
var s=url.get("s");
return kind==="sig"?(s?decodeURIComponent(s):null):(url.get("n")==null?null:url.get("n"));
}};
})(_yt_player);
`, candidateExpr)
	return out.Bytes(), nil
}

func isWindowThisStatement(src []byte, stmt jsStmt) bool {
	text := bytes.Join(bytes.Fields(src[stmt.start:stmt.end]), nil)
	text = bytes.TrimSuffix(text, []byte(";"))
	return string(text) == "varwindow=this"
}

func isKeywordTok(src []byte, t jsTok) bool {
	return t.kind == tokIdent && isKeywordWord(src, t)
}

func skipBalanced(toks []jsTok, i int) int {
	if i >= len(toks) {
		return i
	}
	depth := 0
	for i < len(toks) {
		t := toks[i]
		if t.kind == tokPunct {
			if isPunctCharTok(t, '(', '[', '{') {
				depth++
			} else if isPunctCharTok(t, ')', ']', '}') {
				depth--
				if depth == 0 {
					return i + 1
				}
			}
		}
		i++
	}
	return i
}

func isPunctCharTok(t jsTok, chars ...byte) bool {
	if t.kind != tokPunct || t.end-t.start != 1 {
		return false
	}
	for _, c := range chars {
		if t.rawChar == c {
			return true
		}
	}
	return false
}

func analyzeSpan(src []byte, stmt jsStmt) (map[string]struct{}, map[string]struct{}) {
	refs := map[string]struct{}{}
	members := map[string]struct{}{}
	var toks []jsTok
	lex := newJSLexer(src, stmt.start, stmt.end)
	for {
		t := lex.next()
		if t.kind == tokEOF {
			break
		}
		t.rawChar = 0
		if t.kind == tokPunct && t.end-t.start == 1 {
			t.rawChar = src[t.start]
		}
		toks = append(toks, t)
	}
	type declState struct {
		depth      int
		expectName bool
		seenEqual  bool
	}
	var decls []declState
	depth := 0
	var prev jsTok
	prev.kind = tokEOF
	for i := 0; i < len(toks); {
		t := toks[i]
		if len(decls) > 0 {
			top := &decls[len(decls)-1]
			if top.depth == depth {
				if t.kind == tokPunct && t.end-t.start == 1 && src[t.start] == ';' {
					decls = decls[:len(decls)-1]
					prev = t
					i++
					continue
				}
				if t.kind == tokPunct && t.end-t.start == 1 && src[t.start] == ',' {
					top.expectName = true
					top.seenEqual = false
					prev = t
					i++
					continue
				}
				if t.kind == tokPunct && t.end-t.start == 1 && src[t.start] == '=' {
					top.expectName = false
					top.seenEqual = true
					prev = t
					i++
					continue
				}
				if (tokWord(src, t, "in") || tokWord(src, t, "of")) && !top.seenEqual {
					decls = decls[:len(decls)-1]
					prev = t
					i++
					continue
				}
				if top.expectName && t.kind == tokIdent && !isKeywordTok(src, t) {
					top.expectName = false
					prev = t
					i++
					continue
				}
			}
		}
		if t.kind == tokTemplateHead {
			depth++
			prev = t
			i++
			continue
		}
		if t.kind == tokTemplateMiddle {
			prev = t
			i++
			continue
		}
		if t.kind == tokTemplateTail {
			if depth > 0 {
				depth--
			}
			for len(decls) > 0 && decls[len(decls)-1].depth > depth {
				decls = decls[:len(decls)-1]
			}
			prev = t
			i++
			continue
		}
		if t.kind == tokPunct {
			if (t.end-t.start == 1 && src[t.start] == '.') || tokIsPunct(src, t, "?.") {
				prev = t
				i++
				continue
			}
			if t.end-t.start == 1 {
				c := src[t.start]
				if c == ')' || c == ']' || c == '}' {
					if depth > 0 {
						depth--
					}
					if (c == ']' || c == '}') && len(decls) > 0 && decls[len(decls)-1].depth == depth && decls[len(decls)-1].expectName {
						decls[len(decls)-1].expectName = false
					}
					for len(decls) > 0 && decls[len(decls)-1].depth > depth {
						decls = decls[:len(decls)-1]
					}
				} else if c == '(' || c == '[' || c == '{' {
					depth++
				}
			}
			prev = t
			i++
			continue
		}
		if t.kind == tokIdent {
			if tokWord(src, t, "var") || tokWord(src, t, "let") || tokWord(src, t, "const") {
				decls = append(decls, declState{depth: depth, expectName: true})
				prev = t
				i++
				continue
			}
			if tokWord(src, t, "function") {
				i++
				if i < len(toks) && toks[i].kind == tokIdent && !isKeywordTok(src, toks[i]) {
					i++
				}
				if i < len(toks) && toks[i].kind == tokPunct && toks[i].end-toks[i].start == 1 && src[toks[i].start] == '(' {
					i = skipBalanced(toks, i)
				}
				prev = toks[max(i-1, 0)]
				continue
			}
			if tokWord(src, t, "catch") {
				i++
				if i < len(toks) && toks[i].kind == tokPunct && toks[i].end-toks[i].start == 1 && src[toks[i].start] == '(' {
					i = skipBalanced(toks, i)
				}
				prev = toks[max(i-1, 0)]
				continue
			}
			if isKeywordTok(src, t) {
				prev = t
				i++
				continue
			}
			if (prev.kind == tokPunct && prev.end-prev.start == 1 && src[prev.start] == '.') || tokIsPunct(src, prev, "?.") {
				prev = t
				i++
				continue
			}
			if i+1 < len(toks) && toks[i+1].kind == tokPunct && toks[i+1].end-toks[i+1].start == 1 && src[toks[i+1].start] == ':' &&
				(prev.kind == tokEOF || (prev.kind == tokPunct && prev.end-prev.start == 1 && (src[prev.start] == '{' || src[prev.start] == ',' || src[prev.start] == ';' || src[prev.start] == '}'))) {
				prev = t
				i++
				continue
			}
			name := string(src[t.start:t.end])
			refs[name] = struct{}{}
			i++
			if name == "g" {
				path := "g"
				for i+1 < len(toks) && (isPunctCharTok(toks[i], '.') || tokIsPunct(src, toks[i], "?.")) && toks[i+1].kind == tokIdent {
					path += "." + string(src[toks[i+1].start:toks[i+1].end])
					members[path] = struct{}{}
					i += 2
				}
				prev = toks[i-1]
			} else {
				prev = t
			}
			continue
		}
		prev = t
		i++
	}
	return refs, members
}

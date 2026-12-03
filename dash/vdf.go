package dash

import "strings"

// parseVDF reads Valve's KeyValues text format (Steam's config.vdf, localconfig.vdf): quoted
// keys followed by a quoted value or a { } block. Keys are lowercased (Steam treats them
// case-insensitively). Values are string or map[string]any.
func parseVDF(s string) map[string]any {
	p := &vdfParser{s: s}
	return p.block()
}

type vdfParser struct {
	s string
	i int
}

// next returns the next token: a quoted string (unescaped), "{" or "}"; "" at the end.
func (p *vdfParser) next() (tok string, quoted bool) {
	for p.i < len(p.s) {
		c := p.s[p.i]
		switch {
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			p.i++
		case c == '/' && p.i+1 < len(p.s) && p.s[p.i+1] == '/':
			for p.i < len(p.s) && p.s[p.i] != '\n' {
				p.i++
			}
		case c == '{' || c == '}':
			p.i++
			return string(c), false
		case c == '"':
			var b strings.Builder
			for p.i++; p.i < len(p.s) && p.s[p.i] != '"'; p.i++ {
				if p.s[p.i] == '\\' && p.i+1 < len(p.s) {
					p.i++
					switch p.s[p.i] {
					case 'n':
						b.WriteByte('\n')
					case 't':
						b.WriteByte('\t')
					default:
						b.WriteByte(p.s[p.i])
					}
					continue
				}
				b.WriteByte(p.s[p.i])
			}
			p.i++
			return b.String(), true
		default: // unquoted token (rare)
			j := p.i
			for p.i < len(p.s) && !strings.ContainsRune(" \t\r\n{}\"", rune(p.s[p.i])) {
				p.i++
			}
			return p.s[j:p.i], true
		}
	}
	return "", false
}

func (p *vdfParser) block() map[string]any {
	m := map[string]any{}
	for {
		key, quoted := p.next()
		if !quoted { // "}" or end
			return m
		}
		val, q := p.next()
		switch {
		case val == "{" && !q:
			m[strings.ToLower(key)] = p.block()
		case q:
			m[strings.ToLower(key)] = val
		default:
			return m
		}
	}
}

// vdfGet follows keys (any case) down nested blocks; nil when a key is missing.
func vdfGet(m map[string]any, keys ...string) any {
	var cur any = m
	for _, k := range keys {
		mm, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = mm[strings.ToLower(k)]
	}
	return cur
}

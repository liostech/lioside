package lang

import (
	"path/filepath"
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui/editor"
)

var pioINILang *editor.Language

func init() {
	pioINILang = &editor.Language{
		Name:        "PlatformIO INI",
		Extensions:  []string{".ini", ".cfg"},
		Filenames:   []string{"platformio.ini"},
		LineComment: ";",
		Brackets: []editor.BracketPair{
			{Open: "[", Close: "]"},
			{Open: "{", Close: "}"},
		},
		AutoClose: []editor.BracketPair{
			{Open: "[", Close: "]"},
			{Open: "{", Close: "}"},
			{Open: `"`, Close: `"`},
		},
		TabSize:   4,
		Tokenizer: editor.TokenizerFunc(tokenizeINI),
	}
}

// LanguageForFile returns the best syntax highlighting language for an embedded project file.
func LanguageForFile(path, text string) *editor.Language {
	base := strings.ToLower(filepath.Base(path))
	ext := strings.ToLower(filepath.Ext(path))

	if base == "platformio.ini" || ext == ".ini" || ext == ".cfg" {
		return pioINILang
	}
	if ext == ".ino" || ext == ".pde" {
		if cpp := editor.LanguageFor("sketch.cpp"); cpp != nil {
			return cpp
		}
	}
	if ext == ".h" || ext == ".hh" || ext == ".hpp" || ext == ".hxx" {
		if cpp := editor.LanguageFor("header.hpp"); cpp != nil {
			return cpp
		}
	}
	if l := editor.LanguageForText(path, text); l != nil {
		return l
	}
	return nil
}

// LSPID returns the LSP languageId for a file path.
func LSPID(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".c":
		return "c"
	case ".cc", ".cpp", ".cxx", ".hpp", ".hh", ".hxx", ".h", ".ino", ".pde":
		return "cpp"
	case ".ini":
		return "ini"
	case ".json":
		return "json"
	case ".py":
		return "python"
	default:
		return "plaintext"
	}
}

// IsCCPP reports whether path is a C/C++/Arduino source or header file suitable for clangd.
func IsCCPP(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".c", ".cc", ".cpp", ".cxx", ".h", ".hh", ".hpp", ".hxx", ".ino":
		return true
	default:
		return false
	}
}

func tokenizeINI(line string, state uint64, tokens []editor.Token) ([]editor.Token, uint64) {
	n := len(line)
	if n == 0 {
		return tokens, 0
	}
	i := 0
	for i < n && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	if i > 0 {
		tokens = append(tokens, editor.Token{End: i, Kind: editor.TokenText})
	}
	if i >= n {
		return tokens, 0
	}

	// Comment line
	if line[i] == ';' || line[i] == '#' {
		return append(tokens, editor.Token{End: n, Kind: editor.TokenComment}), 0
	}

	// Section header: [env:esp32dev]
	if line[i] == '[' {
		end := strings.IndexByte(line[i:], ']')
		if end >= 0 {
			closeIdx := i + end + 1
			tokens = append(tokens, editor.Token{End: closeIdx, Kind: editor.TokenKeyword})
			if closeIdx < n {
				tokens = append(tokens, editor.Token{End: n, Kind: editor.TokenComment})
			}
			return tokens, 0
		}
		return append(tokens, editor.Token{End: n, Kind: editor.TokenInvalid}), 0
	}

	// Indented multi-line value (e.g. lib_deps or build_flags item)
	if i > 0 {
		return tokenizeINIValue(line, i, tokens), 0
	}

	// Key = value
	eq := strings.IndexByte(line[i:], '=')
	if eq >= 0 {
		keyEnd := i + eq
		tokens = append(tokens, editor.Token{End: keyEnd, Kind: editor.TokenProperty})
		tokens = append(tokens, editor.Token{End: keyEnd + 1, Kind: editor.TokenOperator})
		return tokenizeINIValue(line, keyEnd+1, tokens), 0
	}

	return append(tokens, editor.Token{End: n, Kind: editor.TokenText}), 0
}

func tokenizeINIValue(line string, start int, tokens []editor.Token) []editor.Token {
	n := len(line)
	if start >= n {
		return tokens
	}
	// Strip inline comment starting with " ;" or " #"
	commentAt := -1
	for j := start; j < n; j++ {
		if (line[j] == ';' || line[j] == '#') && (j == start || line[j-1] == ' ' || line[j-1] == '\t') {
			commentAt = j
			break
		}
	}
	valEnd := n
	if commentAt >= 0 {
		valEnd = commentAt
	}

	val := strings.TrimSpace(line[start:valEnd])
	kind := editor.TokenString
	switch {
	case isNumeric(val):
		kind = editor.TokenNumber
	case strings.HasPrefix(val, "-D") || strings.HasPrefix(val, "-I") || strings.HasPrefix(val, "-O") || strings.HasPrefix(val, "${"):
		kind = editor.TokenMeta
	case val == "true" || val == "false" || val == "yes" || val == "no":
		kind = editor.TokenConstant
	}
	tokens = append(tokens, editor.Token{End: valEnd, Kind: kind})
	if commentAt >= 0 {
		tokens = append(tokens, editor.Token{End: n, Kind: editor.TokenComment})
	}
	return tokens
}

func isNumeric(s string) bool {
	if s == "" {
		return false
	}
	if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
		if len(s) == 2 {
			return false
		}
		for _, r := range s[2:] {
			if !strings.ContainsRune("0123456789abcdefABCDEF", r) {
				return false
			}
		}
		return true
	}
	for _, r := range s {
		if !unicode.IsDigit(r) && r != '.' && r != 'L' && r != 'U' {
			return false
		}
	}
	return true
}

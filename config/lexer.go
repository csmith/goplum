package config

import (
	"bufio"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"
)

type token struct {
	Class  tokenClass
	Line   int
	Column int
	Value  any
}

type tokenClass int

const (
	tokenError         tokenClass = iota // Parsing error - value is the error text
	tokenEOF                             // End of file
	tokenBlockStart                      // {
	tokenBlockEnd                        // }
	tokenIdentifier                      // 'foo' in 'foo = "bar"', or 'foo { ... }'
	tokenAssignment                      // '=' in 'foo = bar'
	tokenString                          // "string" - value is unquoted string
	tokenInt                             // 123 - value is an int
	tokenFloat                           // 1.234 - value is a float32
	tokenDuration                        // 10d3m - value is a time.Duration
	tokenBoolean                         // true/false - value is a boolean
	tokenDelimiter                       // ,
	tokenFunctionStart                   // (
	tokenFunctionEnd                     // )
	tokenArrayStart                      // [
	tokenArrayEnd                        // ]
	tokenAlert                           // alert
	tokenDefaults                        // defaults
	tokenCheck                           // check
	tokenPlugin                          // plugin
	tokenGroup                           // group
	tokenInclude                         // include
)

var tokenNames = map[tokenClass]string{
	tokenError:         "error",
	tokenEOF:           "EOF",
	tokenBlockStart:    "start of block",
	tokenBlockEnd:      "end of block",
	tokenIdentifier:    "identifier",
	tokenAssignment:    "assignment",
	tokenString:        "quoted string",
	tokenInt:           "integer",
	tokenFloat:         "float",
	tokenDuration:      "duration",
	tokenBoolean:       "boolean",
	tokenDelimiter:     "delimiter",
	tokenFunctionStart: "start of function arguments",
	tokenFunctionEnd:   "end of function arguments",
	tokenArrayStart:    "start of array",
	tokenArrayEnd:      "end of array",
	tokenAlert:         "alert keyword",
	tokenDefaults:      "defaults keyword",
	tokenCheck:         "check keyword",
	tokenPlugin:        "plugin keyword",
	tokenGroup:         "group keyword",
	tokenInclude:       "include keyword",
}

var keywords = map[string]tokenClass{
	"defaults": tokenDefaults,
	"alert":    tokenAlert,
	"check":    tokenCheck,
	"plugin":   tokenPlugin,
	"group":    tokenGroup,
	"include":  tokenInclude,
}

var booleans = map[string]bool{
	"true":  true,
	"on":    true,
	"yes":   true,
	"false": false,
	"off":   false,
	"no":    false,
}

var symbols = map[rune]tokenClass{
	'{': tokenBlockStart,
	'}': tokenBlockEnd,
	'=': tokenAssignment,
	',': tokenDelimiter,
	'(': tokenFunctionStart,
	')': tokenFunctionEnd,
	'[': tokenArrayStart,
	']': tokenArrayEnd,
}

var durations = map[rune]time.Duration{
	's': time.Second,
	'm': time.Minute,
	'h': time.Hour,
	'd': 24 * time.Hour,
	'w': 7 * 24 * time.Hour,
}

var stringEscapes = map[rune]rune{
	'n':  '\n',
	'r':  '\r',
	't':  '\t',
	'\\': '\\',
	'"':  '"',
}

const eof = rune(-1)

type stateFunc func(*Lexer) stateFunc

type Lexer struct {
	line   int
	column int
	reader *bufio.Reader
	state  stateFunc
	output chan token
	atEOF  bool
}

func NewLexer(reader io.Reader) *Lexer {
	return &Lexer{
		line:   1,
		column: 0,
		reader: bufio.NewReader(reader),
		state:  lex,
		output: make(chan token),
	}
}

func (l *Lexer) Lex() {
	for l.state != nil {
		l.state = l.state(l)
	}
}

func (l *Lexer) next() rune {
	r, _, err := l.reader.ReadRune()
	if err != nil {
		if err == io.EOF {
			l.atEOF = true
			return eof
		}
		panic(err)
	}
	l.column++
	return r
}

// backup unreads the last rune. Reading again after EOF gives EOF, so backing up from it does nothing.
func (l *Lexer) backup() {
	if l.atEOF {
		return
	}
	if err := l.reader.UnreadRune(); err != nil {
		panic(err)
	}
	l.column--
}

func (l *Lexer) emit(class tokenClass, width int, value any) {
	l.output <- token{
		Class:  class,
		Line:   l.line,
		Column: l.column - width,
		Value:  value,
	}

	if class == tokenEOF || class == tokenError {
		close(l.output)
	}
}

func lex(lexer *Lexer) stateFunc {
	for {
		r := lexer.next()
		symbol, isSymbol := symbols[r]
		switch {
		case r == eof:
			lexer.emit(tokenEOF, 0, nil)
			return nil
		case r == '\n':
			lexer.line++
			lexer.column = 0
		case r == '"':
			return lexString
		case r == '#':
			return lexComment
		case unicode.IsLetter(r):
			lexer.backup()
			return lexIdentifier
		case unicode.IsNumber(r) || r == '.' || r == '-':
			lexer.backup()
			return lexNumber
		case isSymbol:
			lexer.emit(symbol, 1, r)
		case unicode.IsSpace(r):
			// Just carry on
		default:
			lexer.emit(tokenError, 1, fmt.Sprintf("unexpected rune %c", r))
			return nil
		}
	}
}

func lexIdentifier(lexer *Lexer) stateFunc {
	builder := strings.Builder{}
	for {
		r := lexer.next()
		switch {
		case unicode.IsLetter(r) || unicode.IsNumber(r) || r == '.' || r == '_':
			builder.WriteRune(r)
		default:
			lexer.backup()
			value := builder.String()
			name := strings.ToLower(value)

			if keyword, ok := keywords[name]; ok {
				lexer.emit(keyword, len(value), value)
			} else if boolean, ok := booleans[name]; ok {
				lexer.emit(tokenBoolean, len(value), boolean)
			} else {
				lexer.emit(tokenIdentifier, len(value), value)
			}
			return lex
		}
	}
}

func lexComment(lexer *Lexer) stateFunc {
	for {
		r := lexer.next()
		if r == eof {
			lexer.emit(tokenEOF, 0, nil)
			return nil
		} else if r == '\n' {
			lexer.backup()
			return lex
		}
	}
}

func lexString(lexer *Lexer) stateFunc {
	width := 1
	builder := strings.Builder{}
	escaped := false
	for {
		r := lexer.next()
		switch {
		case r == eof || r == '\n':
			lexer.emit(tokenError, width, "unterminated string literal")
			return nil
		case escaped:
			width++
			sub, ok := stringEscapes[r]
			if !ok {
				lexer.emit(tokenError, width, fmt.Sprintf("invalid character escape %c", r))
				return nil
			}
			builder.WriteRune(sub)
			escaped = false
		case r == '\\':
			escaped = true
			width++
		case r == '"':
			width++
			lexer.emit(tokenString, width, builder.String())
			return lex
		default:
			width++
			builder.WriteRune(r)
		}
	}
}

func lexNumber(lexer *Lexer) stateFunc {
	width := 0
	builder := strings.Builder{}
	isDuration := false
	hasPeriod := false
	var duration time.Duration

	for {
		r := lexer.next()
		multiplier, isDurationUnit := durations[r]
		switch {
		case r == '-' && width == 0:
			width++
			builder.WriteRune(r)
		case unicode.IsNumber(r):
			width++
			builder.WriteRune(r)
		case r == '.':
			width++

			if hasPeriod {
				lexer.emit(
					tokenError,
					width,
					fmt.Sprintf("invalid numeric literal %s: multiple periods", builder.String()),
				)
				return nil
			}

			builder.WriteRune(r)
			hasPeriod = true
		case isDurationUnit:
			width++

			if r == 'm' {
				if lexer.next() == 's' {
					width++
					multiplier = time.Millisecond
				} else {
					lexer.backup()
				}
			}

			total, err := addDuration(duration, builder.String(), multiplier)
			if err != nil {
				lexer.emit(tokenError, width, err.Error())
				return nil
			}

			isDuration = true
			duration = total
			builder.Reset()
		case isDuration:
			lexer.backup()
			if builder.Len() > 0 {
				lexer.emit(
					tokenError,
					width,
					fmt.Sprintf("invalid duration quantity '%s': missing unit", builder.String()),
				)
				return nil
			}
			lexer.emit(tokenDuration, width, duration)
			return lex
		case hasPeriod:
			lexer.backup()
			value, err := strconv.ParseFloat(builder.String(), 64)
			if err != nil {
				lexer.emit(tokenError, width, fmt.Sprintf("invalid float literal '%s': %v", builder.String(), err))
				return nil
			}
			lexer.emit(tokenFloat, width, value)
			return lex
		default:
			lexer.backup()
			value, err := strconv.Atoi(builder.String())
			if err != nil {
				lexer.emit(tokenError, width, fmt.Sprintf("invalid integer literal '%s': %v", builder.String(), err))
				return nil
			}
			lexer.emit(tokenInt, width, value)
			return lex
		}
	}
}

func addDuration(total time.Duration, quantity string, multiplier time.Duration) (time.Duration, error) {
	value, err := strconv.Atoi(quantity)
	if err != nil {
		return 0, fmt.Errorf("invalid duration quantity '%s': %v", quantity, err)
	}
	if value < 0 {
		return 0, fmt.Errorf("invalid duration quantity '%s': durations can't be negative", quantity)
	}
	if time.Duration(value) > math.MaxInt64/multiplier || total > math.MaxInt64-multiplier*time.Duration(value) {
		return 0, fmt.Errorf("invalid duration quantity '%s': duration is too long", quantity)
	}
	return total + multiplier*time.Duration(value), nil
}

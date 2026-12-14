// Package jsonfile reads, writes, validates and edits Composer's JSON files as Composer\Json\JsonFile,
// JsonManipulator and Composer\Config\JsonConfigSource do, so edits keep the file's layout byte for byte.
package jsonfile

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/jsonlint"
	"github.com/WendellAdriel/pico/internal/jsonschema"
	"github.com/WendellAdriel/pico/internal/manifestname"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/ui"
)

// DefaultIndent is JsonFile::INDENT_DEFAULT.
const DefaultIndent = "    "

// ParsingError is Composer's ParsingException for a file that is not valid JSON.
type ParsingError struct {
	Message string
	Lint    *jsonlint.Error
	// File names the input in Pico's card. Empty means an unnamed input.
	File string
}

func (e *ParsingError) Error() string { return e.Message }

func (e *ParsingError) Card() ui.Card {
	name := strings.TrimPrefix(e.File, "./")
	if name == "" {
		name = "The input"
	}
	card := ui.Card{Tone: ui.ToneError, Title: ui.Escape(name + " isn't valid JSON")}
	if e.Lint != nil {
		for line := range strings.SplitSeq(e.Lint.Message, "\n") {
			card.Body = append(card.Body, ui.Escape(line))
		}
	}
	if filepath.Base(e.File) == "composer.json" {
		card.Try = []string{"<pico-name>pico validate</pico-name> <pico-muted>checks it in detail</pico-muted>"}
	}
	return card
}

// ValidationError is Composer's JsonValidationException.
type ValidationError struct {
	Message string
	Errors  []string
}

func (e *ValidationError) Error() string { return e.Message }

func (e *ValidationError) Card() ui.Card {
	lines := strings.Split(e.Message, "\n")
	card := ui.Card{Tone: ui.ToneError, Title: "The JSON doesn't match its schema"}
	for _, line := range append(lines[1:], e.Errors...) {
		if line = strings.TrimSpace(line); line != "" {
			card.Body = append(card.Body, ui.Escape(strings.Replace(line, "- ", "• ", 1)))
		}
	}
	for _, name := range []string{"composer.json", manifestname.DefaultYAML} {
		if strings.Contains(lines[0], name) {
			card.Title = name + " doesn't match its schema"
			card.Try = []string{"<pico-name>pico validate</pico-name> <pico-muted>checks it in detail</pico-muted>"}
		}
	}
	return card
}

// File is a JSON file on disk.
type File struct {
	Path   string
	indent string
	// content is the file's content as the last Read or Write left it.
	content string
}

// Content is the file's content as the last Read or Write left it, or "" before either.
func (f *File) Content() string { return f.content }

// New returns the file at path.
func New(path string) *File {
	return &File{Path: path, indent: DefaultIndent}
}

// Exists reports whether the file exists, as is_file does.
func (f *File) Exists() bool {
	return fsutil.IsFile(f.Path)
}

// Read parses the file with arrays for objects, as JsonFile::read does, and remembers its indentation for
// Write.
func (f *File) Read() (any, error) {
	if !fsutil.IsReadable(f.Path) {
		return nil, errors.New("Could not read " + f.Path + "\n\nThe file \"" + f.Path + "\" is not readable.")
	}
	data, err := os.ReadFile(f.Path)
	if err != nil {
		return nil, errors.New("Could not read " + f.Path)
	}
	f.indent = DetectIndenting(string(data))
	f.content = string(data)
	return ParseJSON(string(data), f.Path)
}

// Write encodes data with Composer's flags and the indentation Read detected, and writes it when it
// changed.
func (f *File) Write(data any) error {
	dir := filepath.Dir(f.Path)
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		if fsutil.Exists(dir) {
			abs, _ := filepath.Abs(dir)
			return errors.New(abs + " exists and is not a directory.")
		}
		if err := os.MkdirAll(dir, 0o777); err != nil { // #nosec G301 -- PHP's mkdir default; the umask applies.
			return errors.New(dir + " does not exist and could not be created.")
		}
	}
	encoded, err := Encode(data, f.indent)
	if err != nil {
		return err
	}
	content := encoded + "\n"
	if current, err := os.ReadFile(f.Path); err == nil && string(current) == content {
		f.content = content
		return nil
	}
	if err := fsutil.SafeFilePutContents(f.Path, []byte(content), 0o666); err != nil {
		return err
	}
	f.content = content
	return nil
}

// ValidateSchema checks the file against Composer's schema, as JsonFile::validateSchema does.
func (f *File) ValidateSchema(mode jsonschema.Mode) error {
	if !fsutil.IsReadable(f.Path) {
		return errors.New("The file \"" + f.Path + "\" is not readable.")
	}
	content, err := os.ReadFile(f.Path)
	if err != nil {
		return err
	}
	data, decodeErr := phpjson.Decode(content, false)
	if decodeErr != nil && string(content) != "null" {
		if err := validateSyntax(string(content), f.Path); err != nil {
			return err
		}
	}
	return ValidateData(f.Path, data, mode)
}

// ValidateData is JsonFile::validateJsonSchema for data decoded without assoc.
func ValidateData(source string, data any, mode jsonschema.Mode) error {
	if errs := jsonschema.Validate(data, mode); len(errs) > 0 {
		return &ValidationError{Message: "\"" + source + "\" does not match the expected JSON schema", Errors: errs}
	}
	return nil
}

// ParseJSON decodes json with arrays for objects, as JsonFile::parseJson does. Invalid JSON returns the
// ParsingError Composer reports for file; an empty file name reports "The input".
func ParseJSON(json, file string) (any, error) {
	data, err := phpjson.DecodeString(json, true)
	if err == nil {
		return data, nil
	}
	if err := validateSyntax(json, file); err != nil {
		return nil, err
	}
	return nil, nil
}

func validateSyntax(json, file string) error {
	subject := "The input"
	if file != "" {
		subject = "\"" + file + "\""
	}
	if lint := jsonlint.Lint(json, 0); lint != nil {
		return &ParsingError{Message: subject + " does not contain valid JSON\n" + lint.Message, Lint: lint, File: file}
	}
	if !utf8.ValidString(json) {
		return errors.New(subject + " is not UTF-8, could not parse as JSON")
	}
	return nil
}

// Encode is JsonFile::encode with Composer's default flags, re-indenting when indent is not four spaces.
func Encode(data any, indent string) (string, error) {
	encoded, err := phpjson.Encode(data, phpjson.ComposerFlags)
	if err != nil {
		return "", encodeError(err)
	}
	if indent == DefaultIndent {
		return encoded, nil
	}
	lines := strings.Split(encoded, "\n")
	for i, line := range lines {
		spaces := len(line) - len(strings.TrimLeft(line, " "))
		if spaces >= 4 {
			lines[i] = strings.Repeat(indent, spaces/4) + line[spaces:]
		}
	}
	return strings.Join(lines, "\n"), nil
}

// EncodeValue is JsonFile::encode for a scalar or a value encoded on one line. A value that does not encode,
// such as a string that is not UTF-8, panics with an encodeFailure, which Manipulator.Apply returns as the
// error JsonFile::encode throws.
func EncodeValue(data any) string {
	encoded, err := phpjson.Encode(data, phpjson.ComposerFlags)
	if err != nil {
		panic(encodeFailure{encodeError(err)})
	}
	return encoded
}

type encodeFailure struct{ err error }

func encodeError(err error) error {
	message := "Unknown error"
	if errors.Is(err, phpjson.ErrUTF8) {
		message = "Malformed UTF-8 characters, possibly incorrectly encoded"
	}
	return errors.New("JSON encoding failed: " + message)
}

// DetectIndenting returns the leading whitespace of the first line that starts with whitespace and a
// quote, or four spaces.
func DetectIndenting(json string) string {
	for line := range strings.SplitSeq(json, "\n") {
		trimmed := strings.TrimLeft(line, " \t")
		if len(trimmed) < len(line) && strings.HasPrefix(trimmed, "\"") {
			return line[:len(line)-len(trimmed)]
		}
	}
	return DefaultIndent
}

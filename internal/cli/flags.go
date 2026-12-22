package cli

import (
	"encoding/json"
	"io"
	"os"
	"strconv"
	"strings"
)

type flagKind int

const (
	flagString flagKind = iota
	flagStringSlice
	flagBool
	flagInt
)

type flagDef struct {
	name     string
	short    string
	kind     flagKind
	setStr   func(string)
	addStr   func(string)
	setBool  func(bool)
	setInt   func(int)
	setCount *int
}

type flagParser struct {
	defs    []*flagDef
	byName  map[string]*flagDef
	byShort map[string]*flagDef
}

func newFlagParser() *flagParser {
	return &flagParser{
		byName:  map[string]*flagDef{},
		byShort: map[string]*flagDef{},
	}
}

func (p *flagParser) add(def *flagDef) {
	p.defs = append(p.defs, def)
	p.byName[def.name] = def
	if def.short != "" {
		p.byShort[def.short] = def
	}
}

func (p *flagParser) String(name, short string, dst *string, set *bool) {
	var count int
	p.add(&flagDef{
		name:  name,
		short: short,
		kind:  flagString,
		setStr: func(v string) {
			*dst = v
			if set != nil {
				*set = true
			}
		},
		setCount: &count,
	})
}

func (p *flagParser) StringSlice(name, short string, dst *[]string) {
	var count int
	p.add(&flagDef{
		name:  name,
		short: short,
		kind:  flagStringSlice,
		addStr: func(v string) {
			*dst = append(*dst, v)
		},
		setCount: &count,
	})
}

func (p *flagParser) Bool(name, short string, dst *bool, set *bool) {
	var count int
	p.add(&flagDef{
		name:  name,
		short: short,
		kind:  flagBool,
		setBool: func(v bool) {
			*dst = v
			if set != nil {
				*set = true
			}
		},
		setCount: &count,
	})
}

func (p *flagParser) Int(name, short string, dst *int, set *bool) {
	var count int
	p.add(&flagDef{
		name:  name,
		short: short,
		kind:  flagInt,
		setInt: func(v int) {
			*dst = v
			if set != nil {
				*set = true
			}
		},
		setCount: &count,
	})
}

// Parse extracts recognized flags anywhere in args (even after positional arguments)
// and returns the remaining positional arguments in order.
func (p *flagParser) Parse(args []string) ([]string, error) {
	pos := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			pos = append(pos, arg)
			continue
		}

		var def *flagDef
		var rawVal string
		hasInlineVal := false

		if strings.HasPrefix(arg, "--") {
			namePart := arg[2:]
			if eq := strings.IndexByte(namePart, '='); eq >= 0 {
				rawVal = namePart[eq+1:]
				namePart = namePart[:eq]
				hasInlineVal = true
			}
			def = p.byName[namePart]
			if def == nil {
				return nil, usageError("unknown flag --%s", namePart)
			}
		} else {
			shortPart := arg[1:]
			if eq := strings.IndexByte(shortPart, '='); eq >= 0 {
				rawVal = shortPart[eq+1:]
				shortPart = shortPart[:eq]
				hasInlineVal = true
			}
			def = p.byShort[shortPart]
			if def == nil {
				return nil, usageError("unknown flag -%s", shortPart)
			}
		}

		switch def.kind {
		case flagBool:
			if hasInlineVal {
				b, err := strconv.ParseBool(rawVal)
				if err != nil {
					return nil, usageError("invalid boolean value %q for --%s", rawVal, def.name)
				}
				def.setBool(b)
			} else {
				def.setBool(true)
			}
		case flagString, flagStringSlice, flagInt:
			val := rawVal
			if !hasInlineVal {
				if i+1 >= len(args) {
					return nil, usageError("flag --%s requires a value", def.name)
				}
				i++
				val = args[i]
			}
			switch def.kind {
			case flagString:
				def.setStr(val)
			case flagStringSlice:
				def.addStr(val)
			case flagInt:
				n, err := strconv.Atoi(val)
				if err != nil {
					return nil, usageError("invalid integer value %q for --%s", val, def.name)
				}
				def.setInt(n)
			}
		}
		*def.setCount++
	}
	return pos, nil
}

// extractGlobalFlags strips global options from anywhere in args before subcommand dispatch,
// without stealing values that belong to a preceding subcommand flag.
func extractGlobalFlags(args []string, opts *GlobalOptions) ([]string, error) {
	rest := make([]string, 0, len(args))
	subcmdBoolFlags := map[string]bool{
		"all": true, "artifact": true, "confirm-all-risks": true, "disable": true,
		"enabled": true, "include": true, "stdin": true, "summary": true,
	}
	expectingSubValue := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if expectingSubValue {
			rest = append(rest, arg)
			expectingSubValue = false
			continue
		}
		if arg == "--" {
			rest = append(rest, args[i:]...)
			break
		}
		if arg == "-h" || arg == "--help" {
			opts.Help = true
			continue
		}
		if !strings.HasPrefix(arg, "--") {
			rest = append(rest, arg)
			if strings.HasPrefix(arg, "-") && len(arg) == 2 && (arg == "-f" || arg == "-d" || arg == "-H" || arg == "-q") {
				expectingSubValue = true
			}
			continue
		}
		name := arg[2:]
		val := ""
		hasInline := false
		if eq := strings.IndexByte(name, '='); eq >= 0 {
			val = name[eq+1:]
			name = name[:eq]
			hasInline = true
		}

		nextVal := func() (string, error) {
			if hasInline {
				return val, nil
			}
			if i+1 >= len(args) {
				return "", usageError("flag --%s requires a value", name)
			}
			i++
			return args[i], nil
		}

		switch name {
		case "url":
			v, err := nextVal()
			if err != nil {
				return nil, err
			}
			opts.URL = v
			opts.URLSet = true
		case "token":
			v, err := nextVal()
			if err != nil {
				return nil, err
			}
			opts.Token = v
			opts.TokenSet = true
		case "direct":
			if hasInline {
				b, err := strconv.ParseBool(val)
				if err != nil {
					return nil, usageError("invalid boolean value %q for --direct", val)
				}
				opts.Direct = b
			} else {
				opts.Direct = true
			}
		case "db":
			v, err := nextVal()
			if err != nil {
				return nil, err
			}
			opts.DBPath = v
			opts.DBSet = true
		case "key-file":
			v, err := nextVal()
			if err != nil {
				return nil, err
			}
			opts.KeyFile = v
			opts.KeyFileSet = true
		case "public-url":
			v, err := nextVal()
			if err != nil {
				return nil, err
			}
			opts.PublicURL = v
			opts.PublicURLSet = true
		case "actor":
			v, err := nextVal()
			if err != nil {
				return nil, err
			}
			opts.Actor = v
		case "timeout":
			v, err := nextVal()
			if err != nil {
				return nil, err
			}
			opts.TimeoutRaw = v
		case "format":
			v, err := nextVal()
			if err != nil {
				return nil, err
			}
			opts.Format = strings.ToLower(strings.TrimSpace(v))
		case "compact":
			if hasInline {
				b, err := strconv.ParseBool(val)
				if err != nil {
					return nil, usageError("invalid boolean value %q for --compact", val)
				}
				opts.Compact = b
			} else {
				opts.Compact = true
			}
		default:
			rest = append(rest, arg)
			if !hasInline && !subcmdBoolFlags[name] {
				expectingSubValue = true
			}
		}
	}
	return rest, nil
}

func parseKeyValue(raw string) (string, string, error) {
	eq := strings.IndexByte(raw, '=')
	if eq <= 0 {
		return "", "", usageError("expected KEY=VALUE format, got %q", raw)
	}
	return raw[:eq], raw[eq+1:], nil
}

func splitCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return []string{}
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func readInputBytes(jsonStr, filePath string, fromStdin bool, stdin io.Reader) ([]byte, bool, error) {
	sources := 0
	if jsonStr != "" {
		sources++
	}
	if filePath != "" {
		sources++
	}
	if fromStdin {
		sources++
	}
	if sources == 0 {
		return nil, false, nil
	}
	if sources > 1 {
		return nil, false, usageError("specify only one of --json, --file, or --stdin")
	}
	if jsonStr != "" {
		return []byte(jsonStr), true, nil
	}
	if filePath != "" {
		if filePath == "-" {
			b, err := io.ReadAll(stdin)
			if err != nil {
				return nil, false, &CLIError{Code: "IO_ERROR", Message: "read stdin: " + err.Error(), ExitCode: ExitError}
			}
			return b, true, nil
		}
		b, err := os.ReadFile(filePath)
		if err != nil {
			return nil, false, &CLIError{Code: "IO_ERROR", Message: "read file: " + err.Error(), ExitCode: ExitError}
		}
		return b, true, nil
	}
	b, err := io.ReadAll(stdin)
	if err != nil {
		return nil, false, &CLIError{Code: "IO_ERROR", Message: "read stdin: " + err.Error(), ExitCode: ExitError}
	}
	return b, true, nil
}

func decodeJSONStrict(raw []byte, dst any) error {
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return usageError("invalid JSON payload: %v", err)
	}
	return nil
}

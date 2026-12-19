package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf16"
)

type completionFlag struct {
	name   string
	values []string
}

var clientCompletionFlags = []completionFlag{
	{name: "--server"}, {name: "--token"}, {name: "--token-file"}, {name: "--user"},
	{name: "--config"}, {name: "--format", values: []string{"table", "json", "plain"}},
	{name: "--debug"}, {name: "--color", values: []string{"auto", "on", "off"}},
	{name: "--update", values: []string{"check", "yes"}},
	{name: "--lang", values: []string{"auto", "en", "es", "zh", "fr", "ar", "de", "ja"}},
	{name: "--shell", values: []string{"completions", "init"}},
	{name: "--admin", values: []string{"server"}},
	{name: "--help"}, {name: "--version"},
}

var clientCompletionCommands = []string{
	"current", "forecast", "alerts", "moon", "moon-calendar", "sun", "locations",
	"severe-weather", "history", "earthquakes", "hurricanes", "login", "logout",
}

var clientCommandDescriptions = map[string]string{
	"current": "Get current weather", "forecast": "Get weather forecast", "alerts": "Get weather alerts",
	"moon": "Get moon phase information", "moon-calendar": "Get moon calendar",
	"sun": "Get sunrise and sunset information", "locations": "List available locations",
	"severe-weather": "Get severe weather alerts", "history": "Get historical weather data",
	"earthquakes": "Get earthquake data", "hurricanes": "Get hurricane data",
	"login": "Authenticate and save token", "logout": "Remove saved token",
}

var clientCommandFlags = map[string][]completionFlag{
	"current":       {{name: "--lat"}, {name: "--lon"}, {name: "--zip"}, {name: "--location"}},
	"forecast":      {{name: "--lat"}, {name: "--lon"}, {name: "--zip"}, {name: "--location"}, {name: "--days"}},
	"alerts":        {{name: "--lat"}, {name: "--lon"}, {name: "--zip"}, {name: "--location"}},
	"moon":          {{name: "--date"}},
	"history":       {{name: "--lat"}, {name: "--lon"}, {name: "--zip"}, {name: "--location"}, {name: "--date"}},
	"earthquakes":   {{name: "--min-mag"}, {name: "--limit"}},
	"hurricanes":    {{name: "--active", values: []string{"true", "false"}}},
	"moon-calendar": {{name: "--location"}, {name: "--lat"}, {name: "--lon"}, {name: "--year"}, {name: "--month"}},
	"sun":           {{name: "--location"}, {name: "--lat"}, {name: "--lon"}, {name: "--date"}},
	"severe-weather": {{name: "--location"}},
}

func completeClientLine(binaryName, line string, cursor int) []string {
	if cursor < 0 {
		cursor = 0
	}
	if cursor > len(line) {
		cursor = len(line)
	}
	before := line[:cursor]
	tokens, partial := completionTokens(before)
	if len(tokens) > 0 && (filepath.Base(tokens[0]) == binaryName || strings.HasSuffix(filepath.Base(tokens[0]), "-cli")) {
		tokens = tokens[1:]
	}
	completeTokens := tokens
	if partial != "" && len(completeTokens) > 0 {
		completeTokens = completeTokens[:len(completeTokens)-1]
	}
	used := make(map[string]bool)
	command := ""
	skipValue := false
	for _, token := range completeTokens {
		if skipValue {
			skipValue = false
			continue
		}
		name := token
		equal := strings.IndexByte(token, '=')
		if equal >= 0 {
			name = token[:equal]
		}
		if strings.HasPrefix(name, "--") {
			used[name] = true
			skipValue = equal < 0 && completionFlagTakesValue(name)
			continue
		}
		if command == "" && !strings.HasPrefix(token, "-") {
			command = token
		}
	}
	if len(completeTokens) > 0 {
		last := completeTokens[len(completeTokens)-1]
		if last == "--shell" && partial == "" {
			return []string{"completions", "init"}
		}
		if (last == "completions" || last == "init") && len(completeTokens) >= 2 && completeTokens[len(completeTokens)-2] == "--shell" {
			return completionPrefix([]string{"bash", "zsh", "fish", "powershell", "pwsh"}, partial)
		}
		for _, flag := range clientCompletionFlags {
			if last == flag.name && len(flag.values) > 0 {
				return completionPrefix(flag.values, partial)
			}
			if last == flag.name && flag.name == "--config" {
				return completeConfigProfiles(partial)
			}
			if strings.HasPrefix(last, flag.name+"=") && len(flag.values) > 0 {
				return completionPrefix(flag.values, strings.TrimPrefix(last, flag.name+"="))
			}
			if strings.HasPrefix(last, "--config=") {
				return completeConfigProfiles(strings.TrimPrefix(last, "--config="))
			}
		}
		for _, flag := range clientCommandFlags[command] {
			if last == flag.name {
				return completionPrefix(flag.values, partial)
			}
		}
	}
	if (partial != "" && strings.HasPrefix(partial, "-")) || partial == "" || command == "" {
		candidates := make([]string, 0, len(clientCompletionFlags)+len(clientCompletionCommands))
		for _, flag := range clientCompletionFlags {
			if !used[flag.name] {
				candidates = append(candidates, flag.name)
			}
		}
		for _, flag := range clientCommandFlags[command] {
			if !used[flag.name] {
				candidates = append(candidates, flag.name)
			}
		}
		if command == "" {
			candidates = append(candidates, clientCompletionCommands...)
		}
		return completionPrefix(candidates, partial)
	}
	return nil
}

func completionFlagTakesValue(name string) bool {
	for _, flag := range clientCompletionFlags {
		if flag.name == name {
			return name != "--debug" && name != "--help" && name != "--version"
		}
	}
	return true
}

func completionTokens(line string) ([]string, string) {
	var tokens []string
	var current strings.Builder
	var quote rune
	escaped := false
	for _, char := range line {
		if escaped {
			current.WriteRune(char)
			escaped = false
			continue
		}
		if char == '\\' && quote != '\'' {
			escaped = true
			continue
		}
		if quote != 0 {
			if char == quote {
				quote = 0
			} else {
				current.WriteRune(char)
			}
			continue
		}
		if char == '\'' || char == '"' {
			quote = char
			continue
		}
		if char == ' ' || char == '\t' || char == '\n' {
			if current.Len() > 0 {
				tokens = append(tokens, current.String())
				current.Reset()
			}
			continue
		}
		current.WriteRune(char)
	}
	partial := current.String()
	if strings.HasSuffix(line, " ") || strings.HasSuffix(line, "\t") {
		if partial != "" {
			tokens = append(tokens, partial)
		}
		partial = ""
	} else if partial != "" {
		tokens = append(tokens, partial)
	}
	return tokens, partial
}

func completionPrefix(candidates []string, prefix string) []string {
	result := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		if strings.HasPrefix(candidate, prefix) {
			result = append(result, candidate)
		}
	}
	sort.Strings(result)
	return result
}

func completeConfigProfiles(prefix string) []string {
	dir, err := ConfigDir()
	if err != nil {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var profiles []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if ext := filepath.Ext(entry.Name()); ext == ".yml" || ext == ".yaml" {
			name := strings.TrimSuffix(entry.Name(), ext)
			if strings.HasPrefix(name, prefix) {
				profiles = append(profiles, name)
			}
		}
	}
	return profiles
}

func runClientCompletion(args []string) error {
	if len(args) != 4 {
		return nil
	}
	line := args[2]
	var cursorUnits int
	cursor := len(line)
	if _, err := fmt.Sscanf(args[3], "%d", &cursorUnits); err == nil {
		cursor = completionCursorByteIndex(line, args[1], cursorUnits)
	}
	for _, candidate := range completeClientLine(filepath.Base(os.Args[0]), line, cursor) {
		fmt.Println(candidate)
	}
	return nil
}

func completionCursorByteIndex(line, shell string, position int) int {
	if position <= 0 {
		return 0
	}
	if shell == "bash" {
		if position > len(line) {
			return len(line)
		}
		return position
	}
	units := 0
	for byteIndex, character := range line {
		characterUnits := 1
		if (shell == "powershell" || shell == "pwsh") && len(utf16.Encode([]rune{character})) == 2 {
			characterUnits = 2
		}
		if units+characterUnits > position {
			return byteIndex
		}
		units += characterUnits
		if units == position {
			return byteIndex + len(string(character))
		}
	}
	return len(line)
}

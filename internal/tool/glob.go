package tool

import (
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

type globMatcher func(string) (bool, error)

func prepareGlob(pattern string) (globMatcher, error) {
	segments, syntaxErr := globSegments(pattern)
	if !slices.Contains(segments, "**") {
		if _, err := filepath.Match(pattern, ""); err != nil {
			return nil, err
		}
		return func(path string) (bool, error) {
			return filepath.Match(pattern, path)
		}, nil
	}
	if syntaxErr != nil {
		return nil, syntaxErr
	}
	return func(path string) (bool, error) {
		return matchRecursiveGlob(segments, strings.Split(path, string(filepath.Separator))), nil
	}, nil
}

func globSegments(pattern string) ([]string, error) {
	var segments []string
	var syntaxErr error
	inClass := false
	start, chunk := 0, 0
	// Match can stop at an unmatched chunk before validating the remaining
	// pattern. Check each run between unescaped stars and separators.
	validate := func(end int) {
		if syntaxErr == nil {
			_, syntaxErr = filepath.Match(pattern[chunk:end], "")
		}
		chunk = end + 1
	}
	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		switch {
		case c == '\\' && runtime.GOOS != "windows":
			i++
		case c == '[':
			inClass = true
		case c == ']':
			inClass = false
		case !inClass && c == filepath.Separator:
			validate(i)
			segments = append(segments, pattern[start:i])
			start = i + 1
		case !inClass && c == '*':
			validate(i)
		}
	}
	validate(len(pattern))
	return append(segments, pattern[start:]), syntaxErr
}

func matchRecursiveGlob(pattern, path []string) bool {
	// reachable[i] means the pattern processed so far matches path[:i].
	reachable := make([]bool, len(path)+1)
	reachable[0] = true
	for index, segment := range pattern {
		if segment == "**" {
			if index == len(pattern)-1 {
				return slices.Contains(reachable[:len(path)], true)
			}
			for i := 1; i <= len(path); i++ {
				reachable[i] = reachable[i] || reachable[i-1]
			}
			continue
		}
		for i := len(path); i > 0; i-- {
			if reachable[i-1] {
				reachable[i], _ = filepath.Match(segment, path[i-1])
			} else {
				reachable[i] = false
			}
		}
		reachable[0] = false
	}
	return reachable[len(path)]
}

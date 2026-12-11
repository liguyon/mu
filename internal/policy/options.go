package policy

import (
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

type optionSet struct {
	validate    func([]*syntax.Word) bool
	shortFlags  string
	shortValues string
	longFlags   string
	longValues  string
	longInline  string // optional values, accepted only with =
	legacyCount bool
}

var defaultOptions = map[string]optionSet{
	"ls": {
		shortFlags:  "aAbBcCdDfFgGhHiklLmnNopqQrRsStuUvwxXZ1",
		shortValues: "ITw",
		longFlags: "all almost-all author escape classify directory dired file-type group-directories-first " +
			"human-readable inode kibibytes literal numeric-uid-gid no-group quote-name recursive reverse " +
			"si size dereference dereference-command-line dereference-command-line-symlink-to-dir " +
			"hide-control-chars show-control-chars context help version",
		longValues: "block-size format hide ignore quoting-style sort tabsize time time-style width",
		longInline: "color hyperlink indicator-style",
	},
	"cat": {
		shortFlags: "AbEenstTuv",
		longFlags:  "number number-nonblank show-all show-ends show-nonprinting show-tabs squeeze-blank help version",
	},
	"head": {
		shortFlags: "qv", shortValues: "cn", legacyCount: true,
		longFlags: "quiet silent verbose help version", longValues: "bytes lines",
	},
	"tail": {
		shortFlags: "fqvF", shortValues: "cns", legacyCount: true,
		longFlags:  "quiet silent verbose retry help version",
		longValues: "bytes lines max-unchanged-stats pid sleep-interval",
		longInline: "follow",
	},
	"wc": {
		shortFlags: "clLmw",
		longFlags:  "bytes chars lines max-line-length words help version",
		longValues: "total",
	},
	"pwd": {
		shortFlags: "LP",
		longFlags:  "logical physical help version",
	},
	"rg": {
		shortFlags:  "0abcFHhiIlLnNoPpqsSuUvVwx.",
		shortValues: "ABCEefgGdjMmrtT",
		longFlags: "auto-hybrid-regex binary byte-offset case-sensitive column count count-matches crlf " +
			"debug files files-with-matches files-without-match fixed-strings follow heading hidden " +
			"ignore-case invert-match json line-buffered line-number line-regexp multiline multiline-dotall " +
			"no-config no-filename no-heading no-ignore no-ignore-dot no-ignore-exclude no-ignore-files " +
			"no-ignore-global no-ignore-parent no-ignore-vcs no-line-number no-messages no-require-git " +
			"null null-data only-matching passthru pcre2 pcre2-version pretty quiet smart-case " +
			"stats text trace trim type-list unrestricted vimgrep with-filename word-regexp help version",
		longValues: "after-context before-context color colors context context-separator encoding engine " +
			"field-context-separator field-match-separator glob iglob ignore-file max-columns max-count max-depth " +
			"max-filesize path-separator regexp file replace sort sortr threads type type-not",
	},
	"fd": {
		shortFlags:  "01aFghHiILpqsuV",
		shortValues: "cCdeEjoSt",
		longFlags: "absolute-path case-sensitive fixed-strings follow full-path glob hidden ignore-case " +
			"no-hidden no-ignore no-ignore-vcs no-require-git null print0 quiet regex unrestricted help version",
		longValues: "base-directory changed-before changed-within color exclude extension ignore-file " +
			"max-depth max-results min-depth owner search-path size threads type",
	},
	"find": {validate: allowFind},
	"sed":  {validate: allowSed},
	"sort": {
		shortFlags: "bCdfghiMmnRrsuVz", shortValues: "kSt",
		longFlags: "check dictionary-order general-numeric-sort help human-numeric-sort ignore-case " +
			"ignore-leading-blanks ignore-nonprinting merge month-sort numeric-sort random-sort reverse stable unique version version-sort zero-terminated",
		longValues: "buffer-size field-separator key parallel sort",
		longInline: "check",
	},
	"git status": {
		shortFlags: "sbvz",
		longFlags:  "branch ignored long no-ahead-behind no-renames porcelain short show-stash untracked-files verbose",
		longInline: "ignore-submodules ignored porcelain renames untracked-files",
	},
	"git diff": {
		shortFlags: "abpswz", shortValues: "U",
		longFlags:  gitDiffFlags + " cached check no-index staged",
		longInline: gitDiffInline + " ignore-submodules",
	},
	"git log": {
		shortFlags: "abgmpqswz", shortValues: "nUL", legacyCount: true,
		longFlags: gitDiffFlags + " all branches date-order decorate first-parent follow graph merges " +
			"no-decorate no-merges oneline reflog remotes reverse tags topo-order",
		longValues: gitLogValues,
		longInline: gitDiffInline + " branches decorate format pretty remotes tags",
	},
	"git show": {
		shortFlags: "abmpswz", shortValues: "nU", legacyCount: true,
		longFlags:  gitDiffFlags + " decorate no-decorate oneline",
		longValues: "max-count",
		longInline: gitDiffInline + " decorate format pretty",
	},
	"git ls-files": {
		shortFlags: "cdikmostuvz", shortValues: "xX",
		longFlags: "abbrev cached debug deleted deduplicate directory eol error-unmatch exclude-standard full-name " +
			"ignored killed modified no-empty-directory others resolve-undo sparse stage unmerged",
		longValues: "exclude exclude-from exclude-per-directory format with-tree",
		longInline: "abbrev",
	},
}

const (
	gitDiffFlags = "binary compact-summary full-index ignore-all-space ignore-blank-lines ignore-space-at-eol " +
		"ignore-space-change name-only name-status no-color no-ext-diff no-patch no-renames no-textconv " +
		"numstat patch patch-with-stat raw reverse shortstat stat summary"
	gitDiffInline = "color diff-algorithm find-copies find-renames stat unified word-diff word-diff-regex"
	gitLogValues  = "after author before date grep max-count since skip until"
)

func (o optionSet) allow(words []*syntax.Word) bool {
	if o.validate != nil {
		return o.validate(words)
	}
	for i := 0; i < len(words); i++ {
		arg, ok := literalWord(words[i])
		if !ok {
			return false
		}
		switch {
		case arg == "--":
			return safeOperands(words[i+1:])
		case arg == "-" || !strings.HasPrefix(arg, "-"):
			continue
		default:
			consumesNext, ok := o.option(arg)
			if !ok {
				return false
			}
			if consumesNext {
				i++
				if i == len(words) || !optionValue(words[i]) {
					return false
				}
			}
		}
	}
	return true
}

func safeOperands(words []*syntax.Word) bool {
	for _, word := range words {
		if !safeWord(word, true) {
			return false
		}
	}
	return true
}

func optionValue(word *syntax.Word) bool {
	value, ok := literalWord(word)
	return ok && (!strings.HasPrefix(value, "-") || value == "-" || descriptor(value[1:]))
}

func (o optionSet) option(arg string) (consumesNext, allowed bool) {
	if long, ok := strings.CutPrefix(arg, "--"); ok {
		name, _, attached := strings.Cut(long, "=")
		switch {
		case hasOption(o.longValues, name):
			return !attached, true
		case hasOption(o.longInline, name) && attached:
			return false, true
		default:
			return false, !attached && hasOption(o.longFlags, name)
		}
	}
	if o.legacyCount && descriptor(arg[1:]) {
		return false, true
	}
	for i, flag := range arg[1:] {
		switch {
		case strings.ContainsRune(o.shortValues, flag):
			return i+2 == len(arg), true
		case !strings.ContainsRune(o.shortFlags, flag):
			return false, false
		}
	}
	return false, true
}

func hasOption(options, name string) bool {
	return name != "" && !strings.ContainsRune(name, ' ') &&
		strings.Contains(" "+options+" ", " "+name+" ")
}

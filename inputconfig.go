package arrans_overlay_workflow_builder

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"github.com/Masterminds/semver"
	"github.com/arran4/arrans_overlay_workflow_builder/util"
	"github.com/google/go-github/v62/github"
	"github.com/stoewer/go-strcase"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
)

var (
	DefaultDesktopFileEnabled = false
)

type Program struct {
	ProgramName            string
	Binary                 map[string][]string
	DesktopFile            string
	Icons                  []string
	Documents              map[string][][]string
	ManualPage             map[string][][]string
	ShellCompletionScripts map[string]map[string][]string
	Dependencies           []string
}

func (p *Program) HasDesktopFile() bool {
	return p.DesktopFile != ""
}

func (p *Program) FirstIcons() string {
	if len(p.Icons) == 0 {
		return ""
	}
	return p.Icons[0]
}

func (p *Program) InstalledFilename() string {
	for _, b := range p.Binary {
		if len(b) > 0 {
			return b[len(b)-1]
		}
	}
	return ""
}

func (p *Program) IsArchived(arch string) bool {
	return len(p.Binary[arch]) > 2
}

func (p *Program) String() string {
	var sb strings.Builder
	if p.ProgramName != "" {
		fmt.Fprintf(&sb, "ProgramName %s\n", p.ProgramName)
	}
	if p.DesktopFile != "" {
		fmt.Fprintf(&sb, "DesktopFile %s\n", p.DesktopFile)
	}
	if len(p.Icons) > 0 {
		fmt.Fprintf(&sb, "Icons %s\n", strings.Join(p.Icons, " "))
	}
	if len(p.Dependencies) > 0 {
		fmt.Fprintf(&sb, "Dependencies %s\n", strings.Join(p.Dependencies, " "))
	}
	MapDoubleStringer(&sb, "Document", p.Documents)
	MapDoubleStringer(&sb, "ManualPage", p.ManualPage)
	DoubleMapStringer(&sb, "ShellCompletionScript", p.ShellCompletionScripts)
	MapStringer(&sb, "Binary", p.Binary)
	return sb.String()
}

func MapStringer(sb *strings.Builder, key string, valueMap map[string][]string) {
	keywords := make([]string, 0, len(valueMap))
	for key := range valueMap {
		keywords = append(keywords, key)
	}
	sort.Strings(keywords)
	for _, kw := range keywords {
		fmt.Fprintf(sb, "%s %s=>%s\n", key, kw, strings.Join(valueMap[kw], " > "))
	}
}

func MapDoubleStringer(sb *strings.Builder, key string, valueMap map[string][][]string) {
	keywords := make([]string, 0, len(valueMap))
	for key := range valueMap {
		keywords = append(keywords, key)
	}
	sort.Strings(keywords)
	for _, kw := range keywords {
		for _, values := range valueMap[kw] {
			fmt.Fprintf(sb, "%s %s=>%s\n", key, kw, strings.Join(values, " > "))
		}
	}
}

func DoubleMapStringer(sb *strings.Builder, key string, valueMap map[string]map[string][]string) {
	keywords := make([]string, 0, len(valueMap))
	for key := range valueMap {
		keywords = append(keywords, key)
	}
	sort.Strings(keywords)
	for _, kw := range keywords {
		subKeywords := make([]string, 0, len(valueMap[kw]))
		for subKey := range valueMap[kw] {
			subKeywords = append(subKeywords, subKey)
		}
		sort.Strings(subKeywords)
		for _, skw := range subKeywords {
			fmt.Fprintf(sb, "%s %s:%s=>%s\n", key, kw, skw, strings.Join(valueMap[kw][skw], " > "))
		}
	}
}

func (p *Program) IsEmpty() bool {
	return len(p.Binary) == 0 &&
		len(p.DesktopFile) == 0 &&
		len(p.Icons) == 0 &&
		len(p.Documents) == 0 &&
		len(p.ManualPage) == 0 &&
		len(p.ShellCompletionScripts) == 0 &&
		len(p.Dependencies) == 0
}

func (p *Program) HasManualPage() bool {
	for _, e := range p.ManualPage {
		for _, ee := range e {
			if len(ee) > 0 {
				return true
			}
		}
	}
	return false
}

func (p *Program) HasCompressedManualPages() bool {
	for _, e := range p.ManualPage {
		for _, ee := range e {
			if len(ee) > 2 {
				switch strings.ToLower(filepath.Ext(ee[len(ee)-2])) {
				case ".gz", ".bz2":
					return true
				}
			}
		}
	}
	return false
}

func (p *Program) HasDocuments() bool {
	for _, e := range p.Documents {
		for _, ee := range e {
			if len(ee) > 0 {
				return true
			}
		}
	}
	return false
}

func (p *Program) HasShellCompletion(shell string) bool {
	for _, e := range p.ShellCompletionScripts {
		for ee := range e {
			if strings.EqualFold(ee, shell) {
				return true
			}
		}
	}
	return false
}

type KeywordedFilenameReference struct {
	Filepath []string
	Keyword  string
}

func (kr *KeywordedFilenameReference) SourceFilepath() string {
	if len(kr.Filepath) <= 1 {
		return strings.Join(kr.Filepath, "/")
	}
	return strings.Join(kr.Filepath[1:len(kr.Filepath)-1], "/")
}

func (kr *KeywordedFilenameReference) DestinationFilename() string {
	if len(kr.Filepath) == 0 {
		return ""
	}
	return kr.Filepath[len(kr.Filepath)-1]
}

func (p *Program) ShellCompletion(shell string) (result []*KeywordedFilenameReference) {
	for kw, e := range p.ShellCompletionScripts {
		for shellName, fp := range e {
			if strings.EqualFold(shellName, shell) {
				result = append(result, &KeywordedFilenameReference{
					Keyword:  kw,
					Filepath: fp,
				})
			}
		}
	}
	return
}

// InputConfig represents a single configuration entry.
type InputConfig struct {
	GeneratedEbuildGentooAuthors *bool
	GeneratedEbuildSourceLicense *string
	GentooAuthors                *bool
	SourceLicense                *string
	EbuildInclude                map[string][]string
	Symlinks                     map[string]string
	EntryNumber                  int
	Type                         string
	GithubProjectUrl             string
	DownloadPageUrl              string
	DownloadRedirect             string
	DownloadBaseUrl              string
	DownloadMatch                string
	VersionPipeline              string
	DownloadPipeline             string
	DownloadRegex                string
	DownloadXPath                string
	TagsCommand                  string
	CustomDownloadUrl            string
	CustomVersionSource          string
	CustomBuildSteps             string
	PreVersionSteps              string
	CustomJobSteps               string
	Category                     string
	EbuildName                   string
	Description                  string
	Homepage                     string
	GithubRepo                   string
	GithubOwner                  string
	License                      string
	MaintainerEmail              string
	MaintainerName               string
	Features                     map[string]string
	Workarounds                  map[string]string
	Programs                     map[string]*Program
	IUse                         []string
	RequiredUse                  []string
}

func (ic *InputConfig) GetPrograms() map[string]*Program {
	return ic.Programs
}

const (
	DefaultCategory = "app-misc"
	DefaultLicense  = "unknown"
)

// String serializes the InputConfig struct back into the configuration file format.
func (ic *InputConfig) String() string {
	var sb strings.Builder

	MapStringer(&sb, "EbuildInclude", ic.EbuildInclude)
	for k, v := range ic.Symlinks {
		fmt.Fprintf(&sb, "Symlink %s=>%s\n", k, v)
	}

	if ic.Type != "" {
		fmt.Fprintf(&sb, "Type %s\n", ic.Type)
	}
	switch ic.Type {
	case "Github AppImage Release":
		if ic.GithubProjectUrl != "" {
			fmt.Fprintf(&sb, "GithubProjectUrl %s\n", ic.GithubProjectUrl)
		}
		if ic.CustomDownloadUrl != "" {
			fmt.Fprintf(&sb, "CustomDownloadUrl %s\n", ic.CustomDownloadUrl)
		}
		if ic.CustomVersionSource != "" {
			fmt.Fprintf(&sb, "CustomVersionSource %s\n", ic.CustomVersionSource)
		}
		if ic.CustomBuildSteps != "" {
			fmt.Fprintf(&sb, "CustomBuildSteps %s\n", ic.CustomBuildSteps)
		}
		if ic.PreVersionSteps != "" {
			fmt.Fprintf(&sb, "PreVersionSteps %s\n", ic.PreVersionSteps)
		}
		if ic.TagsCommand != "" {
			fmt.Fprintf(&sb, "TagsCommand %s\n", ic.TagsCommand)
		}
		if len(ic.IUse) > 0 {
			fmt.Fprintf(&sb, "IUse %s\n", strings.Join(ic.IUse, " "))
		}
		if len(ic.RequiredUse) > 0 {
			for _, requiredUse := range ic.RequiredUse {
				fmt.Fprintf(&sb, "RequiredUse %s\n", requiredUse)
			}
		}
	case "Web AppImage":
		if ic.DownloadPageUrl != "" {
			fmt.Fprintf(&sb, "DownloadPageUrl %s\n", ic.DownloadPageUrl)
		}
		if ic.DownloadRedirect != "" {
			fmt.Fprintf(&sb, "DownloadRedirect %s\n", ic.DownloadRedirect)
		}
		if ic.DownloadMatch != "" {
			fmt.Fprintf(&sb, "DownloadMatch %s\n", ic.DownloadMatch)
		}
		if ic.CustomDownloadUrl != "" {
			fmt.Fprintf(&sb, "CustomDownloadUrl %s\n", ic.CustomDownloadUrl)
		}
		if ic.CustomVersionSource != "" {
			fmt.Fprintf(&sb, "CustomVersionSource %s\n", ic.CustomVersionSource)
		}
		if ic.CustomBuildSteps != "" {
			fmt.Fprintf(&sb, "CustomBuildSteps %s\n", ic.CustomBuildSteps)
		}
		if ic.PreVersionSteps != "" {
			fmt.Fprintf(&sb, "PreVersionSteps %s\n", ic.PreVersionSteps)
		}
		if ic.TagsCommand != "" {
			fmt.Fprintf(&sb, "TagsCommand %s\n", ic.TagsCommand)
		}
	case "Web Binary":
		if ic.DownloadBaseUrl != "" {
			fmt.Fprintf(&sb, "DownloadBaseUrl %s\n", ic.DownloadBaseUrl)
		}
		if ic.DownloadPageUrl != "" {
			fmt.Fprintf(&sb, "DownloadPageUrl %s\n", ic.DownloadPageUrl)
		}
		if ic.DownloadMatch != "" {
			fmt.Fprintf(&sb, "DownloadMatch %s\n", ic.DownloadMatch)
		}
		if ic.VersionPipeline != "" {
			fmt.Fprintf(&sb, "VersionPipeline %s\n", ic.VersionPipeline)
		}
		if ic.DownloadPipeline != "" {
			fmt.Fprintf(&sb, "DownloadPipeline %s\n", ic.DownloadPipeline)
		}
		if ic.DownloadRegex != "" {
			fmt.Fprintf(&sb, "DownloadRegex %s\n", ic.DownloadRegex)
		}
		if ic.DownloadXPath != "" {
			fmt.Fprintf(&sb, "DownloadXPath %s\n", ic.DownloadXPath)
		}
	}
	switch ic.Type {
	case "Github AppImage Release", "Web AppImage":
		if ic.Category != "" {
			fmt.Fprintf(&sb, "Category %s\n", ic.Category)
		}
		if ic.EbuildName != "" {
			fmt.Fprintf(&sb, "EbuildName %s\n", ic.EbuildName)
		}
		if ic.Description != "" {
			fmt.Fprintf(&sb, "Description %s\n", ic.Description)
		}
		if ic.Homepage != "" {
			fmt.Fprintf(&sb, "Homepage %s\n", ic.Homepage)
		}
		if ic.License != "" {
			fmt.Fprintf(&sb, "License %s\n", ic.License)
		}
		if ic.GentooAuthors != nil {
			fmt.Fprintf(&sb, "GentooAuthors %v\n", *ic.GentooAuthors)
		}
		if ic.GeneratedEbuildGentooAuthors != nil {
			fmt.Fprintf(&sb, "GeneratedEbuildGentooAuthors %v\n", *ic.GeneratedEbuildGentooAuthors)
		}
		if ic.SourceLicense != nil {
			fmt.Fprintf(&sb, "SourceLicense %s\n", *ic.SourceLicense)
		}
		if ic.GeneratedEbuildSourceLicense != nil {
			fmt.Fprintf(&sb, "GeneratedEbuildSourceLicense %s\n", *ic.GeneratedEbuildSourceLicense)
		}
		if ic.MaintainerEmail != "" {
			fmt.Fprintf(&sb, "MaintainerEmail %s\n", ic.MaintainerEmail)
		}
		if ic.MaintainerName != "" {
			fmt.Fprintf(&sb, "MaintainerName %s\n", ic.MaintainerName)
		}
		features := ic.FeatureString()
		for _, feature := range features {
			if len(ic.Features[feature]) == 0 {
				fmt.Fprintf(&sb, "Feature %s\n", feature)
			} else {
				fmt.Fprintf(&sb, "Feature %s => %s\n", feature, ic.Features[feature])
			}
		}

		workarounds := ic.WorkaroundString()
		for _, workaround := range workarounds {
			if len(ic.Workarounds[workaround]) == 0 {
				fmt.Fprintf(&sb, "Workaround %s\n", workaround)
			} else {
				fmt.Fprintf(&sb, "Workaround %s => %s\n", workaround, ic.Workarounds[workaround])
			}
		}
		programs := ic.ProgramsString()
		for _, programName := range programs {
			sb.WriteString(ic.Programs[programName].String())
		}
	case "Github Binary Release", "Github Cmake Release", "Web Binary":
		if ic.GithubProjectUrl != "" {
			fmt.Fprintf(&sb, "GithubProjectUrl %s\n", ic.GithubProjectUrl)
		}
		if ic.CustomDownloadUrl != "" {
			fmt.Fprintf(&sb, "CustomDownloadUrl %s\n", ic.CustomDownloadUrl)
		}
		if ic.CustomVersionSource != "" {
			fmt.Fprintf(&sb, "CustomVersionSource %s\n", ic.CustomVersionSource)
		}
		if ic.CustomBuildSteps != "" {
			fmt.Fprintf(&sb, "CustomBuildSteps %s\n", ic.CustomBuildSteps)
		}
		if ic.PreVersionSteps != "" {
			fmt.Fprintf(&sb, "PreVersionSteps %s\n", ic.PreVersionSteps)
		}
		if ic.TagsCommand != "" {
			fmt.Fprintf(&sb, "TagsCommand %s\n", ic.TagsCommand)
		}
		if ic.Category != "" {
			fmt.Fprintf(&sb, "Category %s\n", ic.Category)
		}
		if ic.EbuildName != "" {
			fmt.Fprintf(&sb, "EbuildName %s\n", ic.EbuildName)
		}
		if ic.Description != "" {
			fmt.Fprintf(&sb, "Description %s\n", ic.Description)
		}
		if ic.Homepage != "" {
			fmt.Fprintf(&sb, "Homepage %s\n", ic.Homepage)
		}
		if ic.License != "" {
			fmt.Fprintf(&sb, "License %s\n", ic.License)
		}
		if ic.GentooAuthors != nil {
			fmt.Fprintf(&sb, "GentooAuthors %v\n", *ic.GentooAuthors)
		}
		if ic.GeneratedEbuildGentooAuthors != nil {
			fmt.Fprintf(&sb, "GeneratedEbuildGentooAuthors %v\n", *ic.GeneratedEbuildGentooAuthors)
		}
		if ic.SourceLicense != nil {
			fmt.Fprintf(&sb, "SourceLicense %s\n", *ic.SourceLicense)
		}
		if ic.GeneratedEbuildSourceLicense != nil {
			fmt.Fprintf(&sb, "GeneratedEbuildSourceLicense %s\n", *ic.GeneratedEbuildSourceLicense)
		}
		if ic.MaintainerEmail != "" {
			fmt.Fprintf(&sb, "MaintainerEmail %s\n", ic.MaintainerEmail)
		}
		if ic.MaintainerName != "" {
			fmt.Fprintf(&sb, "MaintainerName %s\n", ic.MaintainerName)
		}
		features := ic.FeatureString()
		for _, feature := range features {
			if len(ic.Features[feature]) == 0 {
				fmt.Fprintf(&sb, "Feature %s\n", feature)
			} else {
				fmt.Fprintf(&sb, "Feature %s => %s\n", feature, ic.Features[feature])
			}
		}

		workarounds := ic.WorkaroundString()
		for _, workaround := range workarounds {
			if len(ic.Workarounds[workaround]) == 0 {
				fmt.Fprintf(&sb, "Workaround %s\n", workaround)
			} else {
				fmt.Fprintf(&sb, "Workaround %s => %s\n", workaround, ic.Workarounds[workaround])
			}
		}
		programs := ic.ProgramsString()
		for _, programName := range programs {
			sb.WriteString(ic.Programs[programName].String())
		}
	default:
		sb.WriteString("# Unknown type\n")
	}

	return sb.String()
}

func (ic *InputConfig) ProgramsString() []string {
	var programs []string
	for key := range ic.Programs {
		programs = append(programs, key)
	}
	sort.Strings(programs)
	return programs
}

func (ic *InputConfig) FeatureString() []string {
	var features []string
	for key := range ic.Features {
		features = append(features, key)
	}
	sort.Strings(features)
	return features
}

func (ic *InputConfig) WorkaroundString() []string {
	var workarounds []string
	for key := range ic.Workarounds {
		workarounds = append(workarounds, key)
	}
	sort.Strings(workarounds)
	return workarounds
}

// ParseInputConfigReader parses the given configuration file and returns a slice of InputConfig structures.
func ParseInputConfigReader(file io.Reader) ([]*InputConfig, error) {
	var configs []*InputConfig
	var parseFields map[string][]string
	var parseProgramFields map[string]map[string][]string
	scanner := bufio.NewScanner(file)
	breakCount := 0
	var lastProgramName string
	var lastPrefix string
	var lineNumber = 0

	for scanner.Scan() {
		originalLine := scanner.Text()
		line := strings.TrimSpace(scanner.Text())
		lineNumber++
		if strings.HasPrefix(line, "#") {
			continue
		}

		if line == "" {
			if breakCount < 0 || parseFields == nil {
				continue
			}
			breakCount++
			var err error
			configs, err = CreateSanitizeAndAppendInputConfig(parseFields, parseProgramFields, configs)
			if err != nil {
				return nil, fmt.Errorf("line %d: sanitiization issue with %d: %w", lineNumber, len(configs), err)
			}
			parseFields = nil
			parseProgramFields = nil
			lastPrefix = ""
			lastProgramName = ""
			continue
		}

		if parseFields == nil {
			parseFields = map[string][]string{
				"Type":                         nil,
				"GithubProjectUrl":             nil,
				"DownloadPageUrl":              nil,
				"DownloadRedirect":             nil,
				"DownloadBaseUrl":              nil,
				"DownloadMatch":                nil,
				"VersionPipeline":              nil,
				"DownloadPipeline":             nil,
				"DownloadRegex":                nil,
				"DownloadXPath":                nil,
				"CustomDownloadUrl":            nil,
				"CustomVersionSource":          nil,
				"CustomBuildSteps":             nil,
				"PreVersionSteps":              nil,
				"CustomJobSteps":               nil,
				"TagsCommand":                  nil,
				"Category":                     {DefaultCategory},
				"EbuildName":                   nil,
				"Description":                  nil,
				"Homepage":                     nil,
				"License":                      {DefaultLicense},
				"GentooAuthors":                nil,
				"SourceLicense":                nil,
				"GeneratedEbuildGentooAuthors": nil,
				"GeneratedEbuildSourceLicense": nil,
				"MaintainerEmail":              nil,
				"MaintainerName":               nil,
				"ProgramName":                  nil,
				"DesktopFile":                  nil,
				"Icons":                        nil,
				"ManualPage":                   nil,
				"Document":                     nil,
				"ShellCompletionScript":        nil,
				"Dependencies":                 nil,
				"Feature":                      nil,
				"Workaround":                   nil,
				"Binary":                       nil,
				"IUse":                         nil,
				"RequiredUse":                  nil,
				"EbuildInclude":                nil,
				"Symlink":                      nil,
			}
			parseProgramFields = map[string]map[string][]string{}
			lastPrefix = ""
			lastProgramName = ""
		}

		if originalLine != "" && (originalLine[0] == ' ' || originalLine[0] == '\t') {
			trimmed := strings.TrimSpace(originalLine)
			if strings.HasPrefix(trimmed, "#") {
				continue
			}
			if lastProgramName != "" && lastPrefix != "" {
				lines := parseProgramFields[lastProgramName][lastPrefix]
				if len(lines) > 0 {
					lines[len(lines)-1] += "\n" + originalLine
				}
			} else if lastPrefix != "" {
				lines := parseFields[lastPrefix]
				if len(lines) > 0 {
					lines[len(lines)-1] += "\n" + originalLine
				}
			}
			continue
		}
		matched := false
		switch {
		case lastProgramName != "":
			for prefix := range parseProgramFields[lastProgramName] {
				if after, ok := strings.CutPrefix(line, prefix); ok {
					withoutPrefix := after
					if withoutPrefix != "" && !unicode.IsSpace(rune(withoutPrefix[0])) {
						continue
					}
					for len(withoutPrefix) > 0 && unicode.IsSpace(rune(withoutPrefix[0])) {
						withoutPrefix = withoutPrefix[1:]
					}
					value := strings.TrimSpace(withoutPrefix)
					if prefix == "ProgramName" {
						lastProgramName = value
						parseProgramFields[lastProgramName] = map[string][]string{
							"ProgramName":           {value},
							"DesktopFile":           nil,
							"Dependencies":          nil,
							"Icons":                 nil,
							"ManualPage":            nil,
							"Document":              nil,
							"ShellCompletionScript": nil,
							"Binary":                nil,
						}
					}
					parseProgramFields[lastProgramName][prefix] = append(parseProgramFields[lastProgramName][prefix], value)
					lastPrefix = prefix
					matched = true
					break
				}
			}
			if matched {
				break
			}
			fallthrough
		default:
			for prefix := range parseFields {
				if after, ok := strings.CutPrefix(line, prefix); ok {
					withoutPrefix := after
					if withoutPrefix != "" && !unicode.IsSpace(rune(withoutPrefix[0])) {
						continue
					}
					for len(withoutPrefix) > 0 && unicode.IsSpace(rune(withoutPrefix[0])) {
						withoutPrefix = withoutPrefix[1:]
					}
					value := strings.TrimSpace(withoutPrefix)
					if prefix == "ProgramName" {
						lastProgramName = value
						parseProgramFields[lastProgramName] = map[string][]string{
							"ProgramName":           {value},
							"DesktopFile":           nil,
							"Icons":                 nil,
							"ManualPage":            nil,
							"Document":              nil,
							"ShellCompletionScript": nil,
							"Dependencies":          nil,
							"Binary":                nil,
						}
					}
					parseFields[prefix] = append(parseFields[prefix], value)
					lastPrefix = prefix
					matched = true
					break
				}
			}
		}

		if !matched {
			return nil, fmt.Errorf("invalid line: %s", line)
		}
		breakCount = 0
	}

	if parseFields != nil {
		var err error
		configs, err = CreateSanitizeAndAppendInputConfig(parseFields, parseProgramFields, configs)
		if err != nil {
			return nil, fmt.Errorf("sanitiization issue with last(%d): %w", len(configs), err)
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}

	return configs, nil
}

func CreateSanitizeAndAppendInputConfig(parsedFields map[string][]string, parsedProgramFields map[string]map[string][]string, configs []*InputConfig) ([]*InputConfig, error) {
	var err error
	currentConfig := &InputConfig{}
	currentConfig.Type, err = onlyOrFail(parsedFields["Type"])
	if err != nil {
		return nil, fmt.Errorf("on Type: %v: %w", parsedFields["Type"], err)
	}
	switch currentConfig.Type {
	case "github-appimage":
		currentConfig.Type = "Github AppImage Release"
	case "github-binary":
		currentConfig.Type = "Github Binary Release"
	case "github-cmake":
		currentConfig.Type = "Github Cmake Release"
	case "web-appimage":
		currentConfig.Type = "Web AppImage"
	case "web-binary":
		currentConfig.Type = "Web Binary"
	}
	switch currentConfig.Type {
	case "Web AppImage":
		currentConfig.DownloadRedirect, err = emptyOrOnlyOrFail(parsedFields["DownloadRedirect"])
		if err != nil {
			return nil, fmt.Errorf("on DownloadRedirect: %v: %w", parsedFields["DownloadRedirect"], err)
		}
		if currentConfig.DownloadRedirect == "" {
			currentConfig.DownloadPageUrl, err = onlyOrFail(parsedFields["DownloadPageUrl"])
			if err != nil {
				return nil, fmt.Errorf("on DownloadPageUrl: %v: %w", parsedFields["DownloadPageUrl"], err)
			}
		}
		currentConfig.DownloadMatch, err = emptyOrOnlyOrFail(parsedFields["DownloadMatch"])
		if err != nil {
			return nil, fmt.Errorf("on DownloadMatch: %v: %w", parsedFields["DownloadMatch"], err)
		}
		currentConfig.VersionPipeline, err = emptyOrOnlyOrFail(parsedFields["VersionPipeline"])
		if err != nil {
			return nil, fmt.Errorf("on VersionPipeline: %v: %w", parsedFields["VersionPipeline"], err)
		}
		currentConfig.DownloadPipeline, err = emptyOrOnlyOrFail(parsedFields["DownloadPipeline"])
		if err != nil {
			return nil, fmt.Errorf("on DownloadPipeline: %v: %w", parsedFields["DownloadPipeline"], err)
		}
		currentConfig.DownloadRegex, err = emptyOrOnlyOrFail(parsedFields["DownloadRegex"])
		if err != nil {
			return nil, fmt.Errorf("on DownloadRegex: %v: %w", parsedFields["DownloadRegex"], err)
		}
		currentConfig.DownloadXPath, err = emptyOrOnlyOrFail(parsedFields["DownloadXPath"])
		if err != nil {
			return nil, fmt.Errorf("on DownloadXPath: %v: %w", parsedFields["DownloadXPath"], err)
		}
	case "Web Binary":
		currentConfig.DownloadBaseUrl, err = emptyOrOnlyOrFail(parsedFields["DownloadBaseUrl"])
		if err != nil {
			return nil, fmt.Errorf("on DownloadBaseUrl: %v: %w", parsedFields["DownloadBaseUrl"], err)
		}
		currentConfig.DownloadPageUrl, err = emptyOrOnlyOrFail(parsedFields["DownloadPageUrl"])
		if err != nil {
			return nil, fmt.Errorf("on DownloadPageUrl: %v: %w", parsedFields["DownloadPageUrl"], err)
		}
		currentConfig.DownloadMatch, err = emptyOrOnlyOrFail(parsedFields["DownloadMatch"])
		if err != nil {
			return nil, fmt.Errorf("on DownloadMatch: %v: %w", parsedFields["DownloadMatch"], err)
		}
		currentConfig.VersionPipeline, err = emptyOrOnlyOrFail(parsedFields["VersionPipeline"])
		if err != nil {
			return nil, fmt.Errorf("on VersionPipeline: %v: %w", parsedFields["VersionPipeline"], err)
		}
		currentConfig.DownloadPipeline, err = emptyOrOnlyOrFail(parsedFields["DownloadPipeline"])
		if err != nil {
			return nil, fmt.Errorf("on DownloadPipeline: %v: %w", parsedFields["DownloadPipeline"], err)
		}
		currentConfig.DownloadRegex, err = emptyOrOnlyOrFail(parsedFields["DownloadRegex"])
		if err != nil {
			return nil, fmt.Errorf("on DownloadRegex: %v: %w", parsedFields["DownloadRegex"], err)
		}
		currentConfig.DownloadXPath, err = emptyOrOnlyOrFail(parsedFields["DownloadXPath"])
		if err != nil {
			return nil, fmt.Errorf("on DownloadXPath: %v: %w", parsedFields["DownloadXPath"], err)
		}
	default:
		currentConfig.GithubProjectUrl, err = onlyOrFail(parsedFields["GithubProjectUrl"])
		if err != nil {
			return nil, fmt.Errorf("on GithubProjectUrl: %v: %w", parsedFields["GithubProjectUrl"], err)
		}
	}
	currentConfig.Category, err = emptyOrLast(parsedFields["Category"])
	if err != nil {
		return nil, fmt.Errorf("on Category: %v: %w", parsedFields["Category"], err)
	}
	currentConfig.EbuildName, err = emptyOrOnlyOrFail(parsedFields["EbuildName"])
	if err != nil {
		return nil, fmt.Errorf("on EbuildName: %v: %w", parsedFields["EbuildName"], err)
	}
	currentConfig.Description, err = emptyOrOnlyOrFail(parsedFields["Description"])
	if err != nil {
		return nil, fmt.Errorf("on Description: %v: %w", parsedFields["Description"], err)
	}
	currentConfig.Homepage, err = emptyOrOnlyOrFail(parsedFields["Homepage"])
	if err != nil {
		return nil, fmt.Errorf("on Homepage: %v: %w", parsedFields["Homepage"], err)
	}
	currentConfig.License, err = emptyOrLast(parsedFields["License"])
	if err != nil {
		return nil, fmt.Errorf("on License: %v: %w", parsedFields["License"], err)
	}
	currentConfig.GentooAuthors = emptyOrLastBoolPtr(parsedFields["GentooAuthors"])
	currentConfig.SourceLicense = emptyOrLastPtr(parsedFields["SourceLicense"])
	if values, ok := parsedFields["GeneratedEbuildGentooAuthors"]; ok && len(values) > 0 {
		val := strings.ToLower(strings.TrimSpace(values[len(values)-1]))
		switch val {
		case "true", "yes", "1", "on":
			b := true
			currentConfig.GeneratedEbuildGentooAuthors = &b
		case "false", "no", "0", "off":
			b := false
			currentConfig.GeneratedEbuildGentooAuthors = &b
		default:
			return nil, fmt.Errorf("invalid boolean value for GeneratedEbuildGentooAuthors: %s", val)
		}
	}
	currentConfig.GeneratedEbuildSourceLicense = emptyOrLastPtr(parsedFields["GeneratedEbuildSourceLicense"])
	currentConfig.MaintainerEmail, err = emptyOrOnlyOrFail(parsedFields["MaintainerEmail"])
	if err != nil {
		return nil, fmt.Errorf("on MaintainerEmail: %v: %w", parsedFields["MaintainerEmail"], err)
	}
	currentConfig.TagsCommand, err = emptyOrOnlyOrFail(parsedFields["TagsCommand"])
	if err != nil {
		return nil, fmt.Errorf("on TagsCommand: %v: %w", parsedFields["TagsCommand"], err)
	}
	currentConfig.CustomDownloadUrl, err = emptyOrOnlyOrFail(parsedFields["CustomDownloadUrl"])
	if err != nil {
		return nil, fmt.Errorf("on CustomDownloadUrl: %v: %w", parsedFields["CustomDownloadUrl"], err)
	}
	currentConfig.CustomVersionSource, err = emptyOrOnlyOrFail(parsedFields["CustomVersionSource"])
	if err != nil {
		return nil, fmt.Errorf("on CustomVersionSource: %v: %w", parsedFields["CustomVersionSource"], err)
	}
	currentConfig.CustomBuildSteps, err = emptyOrOnlyOrFail(parsedFields["CustomBuildSteps"])
	if err != nil {
		return nil, fmt.Errorf("on CustomBuildSteps: %v: %w", parsedFields["CustomBuildSteps"], err)
	}
	currentConfig.PreVersionSteps, err = emptyOrOnlyOrFail(parsedFields["PreVersionSteps"])
	if err != nil {
		return nil, fmt.Errorf("on PreVersionSteps: %v: %w", parsedFields["PreVersionSteps"], err)
	}
	currentConfig.CustomJobSteps, err = emptyOrOnlyOrFail(parsedFields["CustomJobSteps"])
	if err != nil {
		return nil, fmt.Errorf("on CustomJobSteps: %v: %w", parsedFields["CustomJobSteps"], err)
	}
	currentConfig.MaintainerName, err = emptyOrOnlyOrFail(parsedFields["MaintainerName"])
	if err != nil {
		return nil, fmt.Errorf("on MaintainerName: %v: %w", parsedFields["MaintainerName"], err)
	}
	if currentConfig.Type == "Web Binary" {
		if currentConfig.TagsCommand == "" && currentConfig.CustomVersionSource == "" && currentConfig.VersionPipeline == "" && currentConfig.DownloadRegex == "" && currentConfig.DownloadXPath == "" {
			return nil, fmt.Errorf("TagsCommand, CustomVersionSource, VersionPipeline, DownloadRegex, or DownloadXPath is required for Web Binary configurations")
		}
	}
	if currentConfig.Type == "Web AppImage" {
		if currentConfig.VersionPipeline != "" {
			return nil, fmt.Errorf("version pipeline is not supported for web appimage, use CustomVersionSource or allow URL resolution to define the version")
		}
	}

	if currentConfig.DownloadPageUrl == "" {
		if currentConfig.DownloadRegex != "" {
			return nil, fmt.Errorf("DownloadRegex requires DownloadPageUrl to be set")
		}
		if currentConfig.DownloadXPath != "" {
			return nil, fmt.Errorf("DownloadXPath requires DownloadPageUrl to be set")
		}
		if currentConfig.DownloadMatch != "" {
			return nil, fmt.Errorf("DownloadMatch requires DownloadPageUrl to be set")
		}
	}

	if currentConfig.Type == "Github AppImage Release" || currentConfig.Type == "Github Binary Release" || currentConfig.Type == "Github Cmake Release" {
		currentConfig.GithubOwner, currentConfig.GithubRepo, err = util.ExtractGithubOwnerRepo(currentConfig.GithubProjectUrl)
		if err != nil {
			return nil, fmt.Errorf("github url parser: %w", err)
		}
	}
	currentConfig.EbuildInclude, err = parseMapStringListType1(parsedFields["EbuildInclude"])
	if err != nil {
		return nil, fmt.Errorf("on EbuildInclude: %v: %w", parsedFields["EbuildInclude"], err)
	}
	currentConfig.Symlinks, err = parseMapType1(parsedFields["Symlink"])
	if err != nil {
		return nil, fmt.Errorf("on Symlink: %v: %w", parsedFields["Symlink"], err)
	}

	currentConfig.Features, err = parseOptionalMapType1(parsedFields["Feature"])
	if err != nil {
		return nil, fmt.Errorf("on Features: %v: %w", parsedFields["Feature"], err)
	}

	if _, err := currentConfig.PublicationGitBackend(); err != nil {
		return nil, err
	}
	if _, err := currentConfig.PublicationRetryNonoverlap(); err != nil {
		return nil, err
	}

	currentConfig.Workarounds, err = parseOptionalMapType1(parsedFields["Workaround"])
	if err != nil {
		return nil, fmt.Errorf("on Workarounds: %v: %w", parsedFields["Workaround"], err)
	}
	if len(parsedFields["IUse"]) > 0 {
		currentConfig.IUse, err = emptyOrAppendStringArray(currentConfig.IUse, parsedFields["IUse"])
		if err != nil {
			return nil, fmt.Errorf("on IUse: %v: %w", parsedFields["IUse"], err)
		}
	}
	for _, reqUse := range parsedFields["RequiredUse"] {
		currentConfig.RequiredUse = append(currentConfig.RequiredUse, strings.TrimSpace(reqUse))
	}
	switch currentConfig.Type {
	case "Github AppImage Release":
		if currentConfig.EbuildName == "" {
			currentConfig.EbuildName = currentConfig.GithubRepo
		}
		currentConfig.EbuildName = util.TrimSuffixes(strings.TrimSuffix(currentConfig.EbuildName, ".ebuild"), "-appimage", "-AppImage") + "-appimage.ebuild"
		if currentConfig.Programs == nil {
			currentConfig.Programs = map[string]*Program{}
		}
	case "Web AppImage":
		if currentConfig.GithubRepo == "" && currentConfig.EbuildName != "" {
			currentConfig.GithubRepo = strings.TrimSuffix(currentConfig.EbuildName, ".ebuild")
		}
		currentConfig.EbuildName = util.TrimSuffixes(strings.TrimSuffix(currentConfig.EbuildName, ".ebuild"), "-appimage", "-AppImage") + "-appimage.ebuild"
		if currentConfig.Programs == nil {
			currentConfig.Programs = map[string]*Program{}
		}
	case "Web Binary":
		if currentConfig.GithubRepo == "" && currentConfig.EbuildName != "" {
			currentConfig.GithubRepo = strings.TrimSuffix(currentConfig.EbuildName, ".ebuild")
		}
		if currentConfig.EbuildName == "" {
			currentConfig.EbuildName = currentConfig.GithubRepo
		}
		currentConfig.EbuildName = util.TrimSuffixes(strings.TrimSuffix(currentConfig.EbuildName, ".ebuild"), "-bin") + "-bin.ebuild"
		if currentConfig.Programs == nil {
			currentConfig.Programs = map[string]*Program{}
		}
	case "Github Binary Release", "Github Cmake Release":
		if currentConfig.EbuildName == "" {
			currentConfig.EbuildName = currentConfig.GithubRepo
		}
		if currentConfig.Type == "Github Binary Release" {
			currentConfig.EbuildName = util.TrimSuffixes(strings.TrimSuffix(currentConfig.EbuildName, ".ebuild"), "-bin") + "-bin.ebuild"
		} else {
			currentConfig.EbuildName = util.TrimSuffixes(currentConfig.EbuildName, ".ebuild") + ".ebuild"
		}
		if currentConfig.Programs == nil {
			currentConfig.Programs = map[string]*Program{}
		}
	default:
		return nil, fmt.Errorf("unknown type: %s", currentConfig.Type)
	}
	program, err := currentConfig.CreateAndSanitizeInputConfigProgram("", parsedFields)
	if err != nil {
		return nil, err
	}
	if program != nil && !program.IsEmpty() {
		currentConfig.Programs[""] = program
	}

	for programName, programFields := range parsedProgramFields {
		program, err := currentConfig.CreateAndSanitizeInputConfigProgram(programName, programFields)
		if err != nil {
			return nil, err
		}
		if program != nil && !program.IsEmpty() {
			currentConfig.Programs[program.ProgramName] = program
		}
	}
	configs = append(configs, currentConfig)
	return configs, nil
}

func (ic *InputConfig) CreateAndSanitizeInputConfigProgram(programName string, programFields map[string][]string) (*Program, error) {
	if programFields == nil {
		return nil, fmt.Errorf("lacking program fields")
	}
	var program = &Program{
		ProgramName: programName,
	}
	var err error
	program.Dependencies, err = emptyOrAppendStringArray(program.Dependencies, programFields["Dependencies"])
	if err != nil {
		return nil, fmt.Errorf("on Dependencies: %v: %w", programFields["Dependencies"], err)
	}
	program.Binary, err = parseMapStringListType1(programFields["Binary"])
	if err != nil {
		return nil, fmt.Errorf("on Binary: %v: %w", programFields["Binary"], err)
	}
	switch ic.Type {
	case "Github AppImage Release", "Web AppImage":
		program.DesktopFile, err = emptyOrOnlyOrFail(programFields["DesktopFile"])
		if err != nil {
			return nil, fmt.Errorf("on DesktopFile: %v: %w", programFields["DesktopFile"], err)
		}
		program.Icons, err = emptyOrAppendStringArray(program.Icons, programFields["Icons"])
		if err != nil {
			return nil, fmt.Errorf("on Icons: %v: %w", programFields["Icons"], err)
		}
		if DefaultDesktopFileEnabled && program.DesktopFile == "" {
			program.DesktopFile = ic.GithubRepo
		}
		if program.DesktopFile != "" {
			program.DesktopFile = util.TrimSuffixes(program.DesktopFile, ".desktop") + ".desktop"
		}
	case "Github Binary Release", "Github Cmake Release", "Web Binary":
		program.Documents, err = parseMapDoubleStringListType1(programFields["Document"])
		if err != nil {
			return nil, fmt.Errorf("on Document: %v: %w", programFields["Document"], err)
		}
		program.ManualPage, err = parseMapDoubleStringListType1(programFields["ManualPage"])
		if err != nil {
			return nil, fmt.Errorf("on ManualPage: %v: %w", programFields["ManualPage"], err)
		}
		program.ShellCompletionScripts, err = parseDoubleMapStringListType1(programFields["ShellCompletionScript"])
		if err != nil {
			return nil, fmt.Errorf("on ShellCompletionScript: %v: %w", programFields["ShellCompletionScript"], err)
		}
	default:
		return nil, fmt.Errorf("unknown type: %s", ic.Type)
	}
	return program, nil
}

func (ic *InputConfig) WorkaroundSemanticVersionWithoutV() bool {
	if ic.Workarounds == nil {
		return false
	}
	_, ok := ic.Workarounds["Semantic Version Without V"]
	return ok
}

func (ic *InputConfig) WorkaroundSemanticVersionPrereleaseHack1() bool {
	if ic.Workarounds == nil {
		return false
	}
	_, ok := ic.Workarounds["Semantic Version Prerelease Hack 1"]
	return ok
}

func (ic *InputConfig) WorkaroundCheckAssetSize() bool {
	if ic.Workarounds == nil {
		return false
	}
	_, ok := ic.Workarounds["Check Asset Size"]
	return ok
}

func (ic *InputConfig) WorkaroundTagPrefix() string {
	if ic.Workarounds == nil {
		return ""
	}
	s := ic.Workarounds["Tag Prefix"]
	return s
}

func (ic *InputConfig) Validate() error {
	// TODO more validation
	for workaround := range ic.Workarounds {
		switch workaround {
		case "Semantic Version Without V":
		case "Semantic Version Prerelease Hack 1":
		case "Version Replacement":
		case "Gentoo Version Regular Expression":
		case "Tag Prefix":
		case "Check Asset Size":
		case "Programs as Alternatives":
		default:
			return fmt.Errorf("unknown workaround: %s", workaround)
		}
	}
	return nil
}

//nolint:unused
//lint:ignore U1000 This function is currently unused but kept for compatibility or future use.
func parseMapType1(a []string) (map[string]string, error) {
	result := make(map[string]string, len(a))
	for i, v := range a {
		s := strings.SplitN(v, "=>", 2)
		if len(s) != 2 {
			return nil, fmt.Errorf("entry %d, can't split %#v", i, v)
		}
		result[strings.TrimSpace(s[0])] = strings.TrimSpace(s[1])
	}
	return result, nil
}

func parseMapStringListType1(a []string) (map[string][]string, error) {
	result := make(map[string][]string, len(a))
	for i, v := range a {
		s := strings.SplitN(v, "=>", 2)
		if len(s) != 2 {
			return nil, fmt.Errorf("entry %d, can't split %#v", i, v)
		}
		for e := range strings.SplitSeq(strings.TrimSpace(s[1]), ">") {
			result[strings.TrimSpace(s[0])] = append(result[strings.TrimSpace(s[0])], strings.TrimSpace(e))
		}
	}
	return result, nil
}

func parseMapDoubleStringListType1(a []string) (map[string][][]string, error) {
	result := make(map[string][][]string, len(a))
	for i, v := range a {
		s := strings.SplitN(v, "=>", 2)
		if len(s) != 2 {
			return nil, fmt.Errorf("entry %d, can't split %#v", i, v)
		}
		var v []string
		for e := range strings.SplitSeq(strings.TrimSpace(s[1]), ">") {
			v = append(v, strings.TrimSpace(e))
		}
		result[strings.TrimSpace(s[0])] = append(result[strings.TrimSpace(s[0])], v)
	}
	return result, nil
}

func parseDoubleMapStringListType1(a []string) (map[string]map[string][]string, error) {
	result := make(map[string]map[string][]string, len(a))
	for i, line := range a {
		kvSplit := strings.SplitN(line, "=>", 2)
		if len(kvSplit) != 2 {
			return nil, fmt.Errorf("entry %d, can't split %#v", i, line)
		}
		keySplit := strings.Split(kvSplit[0], ":")
		if len(kvSplit) != 2 {
			return nil, fmt.Errorf("entry %d, can't split key %#v", i, kvSplit[0])
		}
		for eps := range strings.SplitSeq(strings.TrimSpace(kvSplit[1]), ">") {
			keySplit1 := strings.TrimSpace(keySplit[0])
			keySplit2 := strings.TrimSpace(keySplit[1])
			if _, ok := result[keySplit1]; !ok {
				result[keySplit1] = make(map[string][]string)
			}
			result[keySplit1][keySplit2] = append(result[keySplit1][keySplit2], strings.TrimSpace(eps))
		}
	}
	return result, nil
}

func parseOptionalMapType1(a []string) (map[string]string, error) {
	result := make(map[string]string, len(a))
	for _, v := range a {
		s := strings.SplitN(v, "=>", 2)
		if len(s) != 2 {
			result[strings.TrimSpace(s[0])] = ""
		} else {
			result[strings.TrimSpace(s[0])] = strings.TrimSpace(s[1])
		}
	}
	return result, nil
}

func emptyOrOnlyOrFail(i []string) (string, error) {
	switch len(i) {
	case 0:
		return "", nil
	case 1:
		return i[0], nil
	default:
		return "", fmt.Errorf("too many values")
	}
}

func emptyOrAppendStringArray(o []string, i []string) ([]string, error) {
	if o == nil {
		o = []string{}
	}
	if len(i) > 0 {
		for _, e := range i {
			for s := range strings.SplitSeq(e, " ") {
				o = append(o, strings.TrimSpace(s))
			}
		}
	}
	return o, nil
}

func emptyOrLast(i []string) (string, error) {
	switch len(i) {
	case 0:
		return "", nil
	default:
		return i[len(i)-1], nil
	}
}

func onlyOrFail(i []string) (string, error) {
	switch len(i) {
	case 0:
		return "", fmt.Errorf("no values")
	case 1:
		return i[0], nil
	default:
		return "", fmt.Errorf("too many values")
	}
}

func AppendToConfigurationFile(config string, ic *InputConfig) error {
	f, err := os.OpenFile(config, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return fmt.Errorf("opening configuration file to append: %w", err)
	}

	if _, err := f.WriteString("\n" + ic.String() + "\n"); err != nil {
		return fmt.Errorf("writing: %w", err)
	}

	defer func() {
		if err := f.Close(); err != nil {
			log.Printf("Error closing file: %s", err)
		}
	}()
	return nil
}

func ReadConfigurationFile(configFn string) ([]*InputConfig, error) {
	var config []*InputConfig
	f, err := os.Open(configFn)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("opening configuration file: %w", err)
	} else if err == nil {
		config, err = ParseInputConfigReader(f)
		if err != nil {
			return nil, fmt.Errorf("parsing configuration file: %w", err)
		}
		defer func() {
			if err := f.Close(); err != nil {
				log.Printf("Error closing file: %s", err)
			}
		}()
	} else {
		config = make([]*InputConfig, 0)
	}
	return config, nil
}

func NewInputConfigurationFromRepo(gitRepo, tagOverride, tagPrefix, ebuildSuffix, sourceType string) (string, *InputConfig, []string, []string, *github.RepositoryRelease, *InputConfig, error) {
	client := github.NewClient(nil)
	if token, ok := os.LookupEnv("GITHUB_TOKEN"); ok {
		client = client.WithAuthToken(token)
	}
	ownerName, repoName, err := util.ExtractGithubOwnerRepo(gitRepo)
	if err != nil {
		return "", nil, nil, nil, nil, nil, fmt.Errorf("github url parse: %w", err)
	}
	log.Printf("Getting details for %s's %s", ownerName, repoName)
	ctx := context.Background()
	repo, _, err := client.Repositories.Get(ctx, ownerName, repoName)
	if err != nil {
		return "", nil, nil, nil, nil, nil, fmt.Errorf("github repo fetch: %w", err)
	}
	var licenseName *string
	if repo.License != nil {
		licenseName = repo.License.Name
	}
	ebuildNamePart := strings.ReplaceAll(repoName, ".", "-")
	ic := &InputConfig{
		Type:             sourceType,
		GithubProjectUrl: gitRepo,
		//Category:          "",
		EbuildName:  strcase.KebabCase(fmt.Sprintf("%s%s", ebuildNamePart, ebuildSuffix)),
		Description: util.StringOrDefault(repo.Description, "TODO"),
		Homepage:    util.StringOrDefault(repo.Homepage, ""),
		GithubRepo:  repoName,
		GithubOwner: ownerName,
		Features:    map[string]string{},
		Workarounds: map[string]string{},
		Programs:    map[string]*Program{},
		License:     util.StringOrDefault(licenseName, "unknown"),
	}
	var versions = []string{}
	var tags = []string{}
	if tagOverride != "" {
		tags = append(tags, tagOverride)
	}
	var releaseInfo *github.RepositoryRelease
	if tagOverride == "" {
		var releasesList []*github.RepositoryRelease
		releasesList, _, err = client.Repositories.ListReleases(ctx, ownerName, repoName, &github.ListOptions{})
		if err != nil {
			return "", nil, nil, nil, nil, nil, fmt.Errorf("github list releases fetch: %w", err)
		}
		for _, release := range releasesList {
			originalTag := release.GetTagName()
			tag := originalTag
			if tagPrefix != "" {
				if !strings.HasPrefix(tag, tagPrefix) {
					continue
				}
				tag = strings.TrimPrefix(tag, tagPrefix)
			}
			v, err := semver.NewVersion(tag)
			if err != nil {
				continue
			}
			if v.Prerelease() != "" {
				ic.Workarounds["Semantic Version Prerelease Hack 1"] = ""
			}
			if releaseInfo == nil {
				releaseInfo = release
			}
		}
		if releaseInfo == nil {
			releaseInfo, _, err = client.Repositories.GetLatestRelease(ctx, ownerName, repoName)
			if err != nil {
				return "", nil, nil, nil, nil, nil, fmt.Errorf("github latest release fetch: %w", err)
			}
		}

		originalTag := releaseInfo.GetTagName()
		tag := originalTag
		if tagPrefix != "" {
			if !strings.HasPrefix(tag, tagPrefix) {
				return "", nil, nil, nil, nil, nil, fmt.Errorf("github latest release tag %s doesn't have prefix %s", tag, tagPrefix)
			}
			tag = strings.TrimPrefix(tag, tagPrefix)
			ic.Workarounds["Tag Prefix"] = tagPrefix
		}
		v, err := semver.NewVersion(tag)
		if err != nil {
			return "", nil, nil, nil, nil, nil, fmt.Errorf("github latest release tag parse %s: %w", tag, err)
		}
		if strings.HasPrefix(tag, "v") {
			tags = []string{originalTag}
			versions = []string{v.String()}
		} else {
			tags = []string{originalTag}
			ic.Workarounds["Semantic Version Without V"] = ""
		}
	} else {
		releaseInfo, _, err = client.Repositories.GetReleaseByTag(ctx, ownerName, repoName, tagOverride)
		if err != nil {
			return "", nil, nil, nil, nil, nil, fmt.Errorf("github latest release fetch: %w", err)
		}
		if !strings.HasPrefix(tagOverride, "v") {
			ic.Workarounds["Semantic Version Without V"] = ""
		}
		tag := releaseInfo.GetTagName()
		if tagPrefix != "" {
			if !strings.HasPrefix(tag, tagPrefix) {
				return "", nil, nil, nil, nil, nil, fmt.Errorf("github latest release tag %s doesn't have prefix %s", tag, tagPrefix)
			}
			tag = strings.TrimPrefix(tag, tagPrefix)
			ic.Workarounds["Tag Prefix"] = tagPrefix
		}
		v, err := semver.NewVersion(tag)
		if err != nil {
			return "", nil, nil, nil, nil, nil, fmt.Errorf("github latest release tag parse %s: %w", tag, err)
		}
		if v.Prerelease() != "" {
			ic.Workarounds["Semantic Version Prerelease Hack 1"] = ""
		}
	}

	log.Printf("Latest release %v", versions)
	return repoName, ic, versions, tags, releaseInfo, nil, nil
}

func (ic *InputConfig) WorkaroundVersionReplacement() string {
	if ic.Workarounds == nil {
		return ""
	}
	return ic.Workarounds["Version Replacement"]
}

func (ic *InputConfig) WorkaroundGentooVersionRegularExpression() string {
	if ic.Workarounds == nil {
		return ""
	}
	return ic.Workarounds["Gentoo Version Regular Expression"]
}

// PublicationGitBackend selects G2's transport without duplicating its scope guard.
func (ic *InputConfig) PublicationGitBackend() (string, error) {
	v, ok := ic.Features["Publication Git Backend"]
	if !ok {
		return "git", nil
	}
	switch v {
	case "git", "go-git":
		return v, nil
	default:
		return "", fmt.Errorf("Feature Publication Git Backend must be git or go-git (got %q)", v)
	}
}

// PublicationRetryNonoverlap is opt-in: default publication is strict.
func (ic *InputConfig) PublicationRetryNonoverlap() (bool, error) {
	v, ok := ic.Features["Publication Retry Nonoverlap"]
	if !ok || v == "false" {
		return false, nil
	}
	if v == "" || v == "true" {
		return true, nil
	}
	return false, fmt.Errorf("Feature Publication Retry Nonoverlap must be true or false (got %q)", v)
}

func (ic *InputConfig) FeatureGenerateMd5Cache() bool {
	if ic.Features == nil {
		return false
	}
	_, ok := ic.Features["Generate Md5 Cache"]
	return ok
}

func (ic *InputConfig) FeatureGenerateOverlay() bool {
	if ic.Features == nil {
		return false
	}
	_, ok := ic.Features["Generate Overlay"]
	return ok
}

func (ic *InputConfig) FeatureUpsertOverlayRepoName() bool {
	if ic.Features == nil {
		return false
	}
	_, ok := ic.Features["Upsert Overlay Repo Name"]
	return ok
}

func (ic *InputConfig) GetVersionPipeline() string {
	if ic.VersionPipeline != "" {
		return ic.VersionPipeline
	}
	if ic.DownloadRegex != "" && ic.DownloadPageUrl != "" {
		return fmt.Sprintf("get(%s) | regex(%s)", ic.DownloadPageUrl, ic.DownloadRegex)
	}
	if ic.DownloadXPath != "" && ic.DownloadPageUrl != "" {
		return fmt.Sprintf("get(%s) | xml | xpath(%s)", ic.DownloadPageUrl, ic.DownloadXPath)
	}
	return ""
}

func (ic *InputConfig) GetDownloadPipeline() string {
	if ic.DownloadPipeline != "" {
		return ic.DownloadPipeline
	}
	if ic.DownloadRegex != "" && ic.DownloadPageUrl != "" {
		return fmt.Sprintf("get(%s) | html_links | regex(%s) | last", ic.DownloadPageUrl, ic.DownloadRegex)
	}
	if ic.DownloadXPath != "" && ic.DownloadPageUrl != "" {
		return fmt.Sprintf("get(%s) | xml | xpath(%s)", ic.DownloadPageUrl, ic.DownloadXPath)
	}
	if ic.DownloadMatch != "" && ic.DownloadPageUrl != "" {
		return fmt.Sprintf("get(%s) | html_links | regex(%s) | last", ic.DownloadPageUrl, ic.DownloadMatch)
	}
	return ""
}

func emptyOrLastBoolPtr(i []string) *bool {
	if len(i) == 0 {
		return nil
	}
	v := strings.ToLower(strings.TrimSpace(i[len(i)-1]))
	b := v == "true" || v == "yes" || v == "1" || v == "on"
	return &b
}

func emptyOrLastPtr(i []string) *string {
	if len(i) == 0 {
		return nil
	}
	v := i[len(i)-1]
	return &v
}

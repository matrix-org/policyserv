package filter

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"unicode"

	"github.com/matrix-org/policyserv/harms"
	"github.com/matrix-org/policyserv/internal"
	"golang.org/x/net/html"
)

const RepetitionFilterName = "RepetitionFilter"

func init() {
	mustRegister(RepetitionFilterName, &RepetitionFilter{})
}

type RepetitionFilter struct {
}

func (r *RepetitionFilter) MakeFor(set *Set) (Instanced, error) {
	return &InstancedRepetitionFilter{
		set:              set,
		maxRepetitions:   internal.Dereference(set.communityConfig.RepetitionFilterMaxRepetitions),
		minPatternLength: internal.Dereference(set.communityConfig.RepetitionFilterMinPatternLength),
		minCoverage:      internal.Dereference(set.communityConfig.RepetitionFilterMinCoverage),
	}, nil
}

type InstancedRepetitionFilter struct {
	set              *Set
	maxRepetitions   int
	minPatternLength int
	minCoverage      float64
}

func (f *InstancedRepetitionFilter) Name() string {
	return RepetitionFilterName
}

func (f *InstancedRepetitionFilter) CheckEvent(ctx context.Context, input *EventInput) (*harms.ContentInfo, error) {
	eventId := input.Event.EventID()
	roomId := input.Event.RoomID().String()

	if input.Event.Type() != "m.room.message" {
		return harms.NeutralContent(), nil
	}

	content := &repetitionContent{}
	err := json.Unmarshal(input.Event.Content(), &content)
	if err != nil {
		return nil, err
	}

	fields := []string{"body", "formatted_body"}
	texts := []string{content.Body, htmlToText(content.FormattedBody)}
	if content.NewContent != nil {
		fields = append(fields, "m.new_content.body", "m.new_content.formatted_body")
		texts = append(texts, content.NewContent.Body, htmlToText(content.NewContent.FormattedBody))
	}

	for i, text := range texts {
		info, err := f.checkTextWithLogging(ctx, text, fmt.Sprintf("%s | %s | %s", eventId, roomId, fields[i]))
		if err != nil {
			return nil, err
		}
		if info.Class() != harms.ContentClassNeutral {
			return info, nil
		}
	}
	return harms.NeutralContent(), nil
}

func (f *InstancedRepetitionFilter) CheckText(ctx context.Context, text string) (*harms.ContentInfo, error) {
	return f.checkTextWithLogging(ctx, text, "CheckText")
}

func (f *InstancedRepetitionFilter) checkTextWithLogging(ctx context.Context, text string, logPrefix string) (*harms.ContentInfo, error) {
	if f.maxRepetitions <= 0 || f.minPatternLength <= 0 || text == "" {
		return harms.NeutralContent(), nil
	}

	maxCount, coverage := measureRepetition(text, f.minPatternLength, f.maxRepetitions)
	if maxCount <= f.maxRepetitions {
		return harms.NeutralContent(), nil
	}

	log.Printf("[%s] Repetition: max count %d, coverage %f", logPrefix, maxCount, coverage)

	if coverage >= f.minCoverage {
		return harms.ProhibitedContent(harms.SpamFlooding), nil
	}

	return harms.NeutralContent(), nil
}

type repetitionContent struct {
	Body          string `json:"body"`
	FormattedBody string `json:"formatted_body"`
	NewContent    *struct {
		Body          string `json:"body"`
		FormattedBody string `json:"formatted_body"`
	} `json:"m.new_content"`
}

var repetitionBlockTags = map[string]bool{
	"br": true, "p": true, "div": true, "li": true, "ul": true, "ol": true, "tr": true, "td": true, "th": true,
	"table": true, "blockquote": true, "pre": true, "hr": true, "h1": true, "h2": true, "h3": true, "h4": true,
	"h5": true, "h6": true, "details": true, "summary": true,
}

var repetitionHiddenTags = map[string]bool{
	"mx-reply": true, "script": true, "style": true,
}

func htmlToText(formatted string) string {
	if formatted == "" {
		return ""
	}

	var visible strings.Builder
	var hidden strings.Builder
	hiddenDepth := 0
	hiddenTag := ""
	tokenizer := html.NewTokenizer(strings.NewReader(formatted))
	for {
		tokenType := tokenizer.Next()
		if tokenType == html.ErrorToken {
			break
		}

		out := &visible
		if hiddenDepth > 0 {
			out = &hidden
		}

		switch tokenType {
		case html.TextToken:
			out.Write(tokenizer.Text())
		case html.StartTagToken, html.EndTagToken, html.SelfClosingTagToken:
			name, _ := tokenizer.TagName()
			tag := string(name)
			if repetitionBlockTags[tag] {
				out.WriteByte(' ')
			}
			if !repetitionHiddenTags[tag] {
				continue
			}
			if hiddenDepth == 0 {
				hiddenTag = tag
			}
			if tag != hiddenTag {
				continue
			}
			if tokenType == html.StartTagToken {
				hiddenDepth++
			} else if tokenType == html.EndTagToken && hiddenDepth > 0 {
				hiddenDepth--
				if hiddenDepth == 0 {
					hidden.Reset()
				}
			}
		}
	}

	if hiddenDepth > 0 {
		visible.WriteByte(' ')
		visible.WriteString(hidden.String())
	}
	return visible.String()
}

func measureRepetition(text string, patternLength int, maxRepetitions int) (int, float64) {
	runes := normalizeForRepetition(text)
	n := len(runes)
	if n < patternLength*(maxRepetitions+1) {
		return 0, 0
	}

	type occurrences struct {
		count    int
		nextFree int
	}

	keys := make([]string, n-patternLength+1)
	seen := make(map[string]*occurrences)
	maxCount := 0
	for i := range keys {
		window := runes[i : i+patternLength]
		if !isMeaningfulWindow(window) {
			continue
		}
		key := string(window)
		keys[i] = key
		o, ok := seen[key]
		if !ok {
			o = &occurrences{}
			seen[key] = o
		}
		if i >= o.nextFree {
			o.count++
			o.nextFree = i + patternLength
			maxCount = max(maxCount, o.count)
		}
	}
	if maxCount <= maxRepetitions {
		return maxCount, 0
	}

	covered := 0
	coveredUntil := 0
	for i, key := range keys {
		if key == "" || seen[key].count <= maxRepetitions {
			continue
		}
		start := max(i, coveredUntil)
		end := i + patternLength
		if end > start {
			covered += end - start
			coveredUntil = end
		}
	}

	return maxCount, float64(covered) / float64(n)
}

func normalizeForRepetition(text string) []rune {
	out := make([]rune, 0, len(text))
	lastWasSpace := true
	for _, r := range strings.ToLower(text) {
		if unicode.In(r, unicode.Cf, unicode.Mn, unicode.Me) {
			continue
		}
		if unicode.IsSpace(r) || isBlankLookalike(r) {
			if !lastWasSpace {
				out = append(out, ' ')
			}
			lastWasSpace = true
			continue
		}
		out = append(out, r)
		lastWasSpace = false
	}
	if len(out) > 0 && out[len(out)-1] == ' ' {
		out = out[:len(out)-1]
	}
	return out
}

func isBlankLookalike(r rune) bool {
	switch r {
	case '\u115F', '\u1160', '\u3164', '\uFFA0', '\u2800':
		return true
	}
	return false
}

func isMeaningfulWindow(window []rune) bool {
	for _, r := range window {
		if unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.Is(unicode.So, r) {
			return true
		}
	}
	return false
}

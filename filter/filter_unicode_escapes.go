package filter

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/matrix-org/policyserv/harms"
	"github.com/matrix-org/policyserv/internal"
)

const UnicodeEscapesFilterName = "UnicodeEscapesFilter"

func init() {
	mustRegister(UnicodeEscapesFilterName, &UnicodeEscapesFilter{})
}

type UnicodeEscapesFilter struct {
}

func (k *UnicodeEscapesFilter) MakeFor(set *Set) (Instanced, error) {
	regex, err := regexp.Compile(fmt.Sprintf(`(?i)(\\u[0-9,a-f]{4,}.+){%d,}`, internal.Dereference(set.communityConfig.UnicodeEscapesFilterMaxEscapes)))
	if err != nil {
		return nil, err
	}
	return &InstancedUnicodeEscapesFilter{
		set:   set,
		regex: regex,
	}, nil
}

type InstancedUnicodeEscapesFilter struct {
	set   *Set
	regex *regexp.Regexp
}

func (f *InstancedUnicodeEscapesFilter) Name() string {
	return UnicodeEscapesFilterName
}

func (f *InstancedUnicodeEscapesFilter) CheckEvent(ctx context.Context, input *EventInput) (*harms.ContentInfo, error) {
	content := &bodyOnly{}
	err := json.Unmarshal(input.Event.Content(), &content)
	if err != nil {
		return nil, err
	}
	return f.CheckText(ctx, content.Body)
}

func (f *InstancedUnicodeEscapesFilter) CheckText(ctx context.Context, text string) (*harms.ContentInfo, error) {
	if strings.TrimSpace(text) == "" {
		return harms.NeutralContent(), nil
	}

	// We check the text twice: once as-is to see how many escapes it has, then again as ASCII to force-encode special characters
	if f.regex.MatchString(text) {
		return harms.ProhibitedContent(harms.SpamFlooding), nil
	}
	ascii := strconv.QuoteToASCII(text)
	if f.regex.MatchString(ascii) {
		return harms.ProhibitedContent(harms.SpamFlooding), nil
	}

	return harms.NeutralContent(), nil
}

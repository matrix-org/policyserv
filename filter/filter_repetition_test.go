package filter

import (
	"strings"
	"testing"

	"github.com/matrix-org/policyserv/config"
	"github.com/matrix-org/policyserv/harms"
	"github.com/matrix-org/policyserv/internal"
	"github.com/matrix-org/policyserv/test"
	"github.com/stretchr/testify/assert"
)

func TestRepetitionFilter(t *testing.T) {
	cnf := &SetConfig{
		CommunityConfig: &config.CommunityConfig{
			RepetitionFilterMaxRepetitions:   internal.Pointer(5),
			RepetitionFilterMinPatternLength: internal.Pointer(8),
			RepetitionFilterMinCoverage:      internal.Pointer(0.8),
		},
		Groups: []*SetGroupConfig{{
			EnabledNames:          []string{RepetitionFilterName},
			CheckedContentClasses: []harms.ContentClass{harms.ContentClassNeutral},
		}},
	}
	memStorage := test.NewMemoryStorage(t)
	defer memStorage.Close()
	ps := test.NewMemoryPubsub(t)
	defer ps.Close()
	set, err := NewSet(cnf, memStorage, ps, test.NewMatrixNotifier(t), nil)
	assert.NoError(t, err)
	assert.NotNil(t, set)

	makeEvent := func(id string, eventType string, body string) *test.BaseClientEvent {
		return &test.BaseClientEvent{
			EventId: id,
			RoomId:  "!foo:example.org",
			Type:    eventType,
			Content: map[string]any{
				"body": body,
			},
		}
	}
	makeHtmlEvent := func(id string, body string, formattedBody string) *test.BaseClientEvent {
		return &test.BaseClientEvent{
			EventId: id,
			RoomId:  "!foo:example.org",
			Type:    "m.room.message",
			Content: map[string]any{
				"body":           body,
				"format":         "org.matrix.custom.html",
				"formatted_body": formattedBody,
			},
		}
	}
	makeEditEvent := func(id string, body string, newBody string) *test.BaseClientEvent {
		return &test.BaseClientEvent{
			EventId: id,
			RoomId:  "!foo:example.org",
			Type:    "m.room.message",
			Content: map[string]any{
				"body": body,
				"m.new_content": map[string]any{
					"body": newBody,
				},
				"m.relates_to": map[string]any{
					"rel_type": "m.replace",
					"event_id": "$original",
				},
			},
		}
	}

	spammy := []*test.BaseClientEvent{
		makeEvent("$spam_lines", "m.room.message", strings.Repeat("repeated\n", 30)),
		makeEvent("$spam_short_unit", "m.room.message", strings.Repeat("spam ", 30)),
		makeEvent("$spam_phrase", "m.room.message", strings.Repeat("repeat this line\n", 10)),
		// \u200b is a zero-width space, e.g. "SpamW\u200bord" renders as "SpamWord" and must still match "spamword"
		makeEvent("$spam_obfuscated", "m.room.message", strings.Repeat("SpamW\u200bord  \n", 15)+strings.Repeat("spamword\n", 15)),
		// \u0337 is a combining short solidus overlay ("Zalgo" text), e.g. "s\u0337p\u0337a\u0337m\u0337" renders as "s̷p̷a̷m̷" and is compared as "spam"
		makeEvent("$spam_zalgo", "m.room.message", strings.Repeat("s\u0337p\u0337a\u0337m\u0337word\n", 30)),
		// \u3164 is the Hangul filler and \u2800 the blank braille pattern; both render as blank space, so "spam\u3164\u3164\u2800" is compared as "spam "
		makeEvent("$spam_blank_lookalike", "m.room.message", strings.Repeat("spam\u3164\u3164\u2800\n", 30)),
	}
	spammyEventOnly := []*test.BaseClientEvent{
		// &#119; is the HTML entity for "w", so "spam&#119;ord" renders as "spamword"
		makeHtmlEvent("$spam_html_only", "hello", strings.Repeat("<p>spam&#119;ord</p>", 30)),
		makeHtmlEvent("$spam_unclosed_reply", "hello", "<mx-reply>"+strings.Repeat("spamword<br>", 30)),
		makeEditEvent("$spam_edit", "* hello", strings.Repeat("spamword\n", 30)),
	}
	neutral := []*test.BaseClientEvent{
		makeEvent("$at_limit", "m.room.message", strings.Repeat("spamword\n", 5)),
		makeEvent("$short_laugh", "m.room.message", strings.Repeat("ha", 20)),
		makeEvent("$whitespace", "m.room.message", strings.Repeat("-", 200)+"\n"+strings.Repeat("    \n", 50)+"ok"),
		makeEvent("$low_coverage", "m.room.message", "Here is a fairly long introduction that is written by hand and does not repeat itself, followed by a short list:\n"+strings.Repeat("same line\n", 6)+"and then some more original text to finish the message off properly, so the repeated part is the minority."),
		makeEvent("$checklist", "m.room.message", "todo:\n- [ ] bump version\n- [ ] update changelog\n- [ ] run tests\n- [ ] tag release\n- [ ] build packages\n- [ ] announce in room\n- [ ] update docs\n"),
	}
	neutralEventOnly := []*test.BaseClientEvent{
		makeHtmlEvent("$html_list", "todo", "<ol><li>bump version</li><li>update changelog</li><li>run tests</li><li>tag release</li><li>build packages</li><li>announce in room</li><li>update docs</li></ol>"),
		makeHtmlEvent("$reply_quoting_spam", "> spam\n\nplease stop", "<mx-reply><blockquote>"+strings.Repeat("spamword<br>", 30)+"</blockquote></mx-reply>please stop"),
		makeEditEvent("$normal_edit", "* fixed typo", "fixed typo"),
	}

	for _, e := range spammy {
		AssertCheckTextAndEvent(t, set, test.MustMakePDU(e), harms.ProhibitedContent(harms.SpamFlooding))
	}
	for _, e := range neutral {
		AssertCheckTextAndEvent(t, set, test.MustMakePDU(e), harms.NeutralContent())
	}
	for _, e := range spammyEventOnly {
		AssertCheckEvent(t, set, test.MustMakePDU(e), harms.ProhibitedContent(harms.SpamFlooding))
	}
	for _, e := range neutralEventOnly {
		AssertCheckEvent(t, set, test.MustMakePDU(e), harms.NeutralContent())
	}
	AssertCheckEvent(t, set, test.MustMakePDU(makeEvent("$wrong_type", "org.example.wrong_event_type_for_filter", strings.Repeat("spamword\n", 30))), harms.NeutralContent())
}

func TestMeasureRepetition(t *testing.T) {
	count, coverage := measureRepetition(strings.Repeat("spam ", 30), 4, 5)
	assert.Equal(t, 30, count)
	assert.Equal(t, 1.0, coverage)

	count, _ = measureRepetition(strings.Repeat("spam ", 30), 8, 5)
	assert.Equal(t, 15, count)

	count, coverage = measureRepetition(strings.Repeat("    ", 100), 4, 5)
	assert.Equal(t, 0, count)
	assert.Equal(t, 0.0, coverage)
}

func TestHtmlToText(t *testing.T) {
	assert.Equal(t, "a & b cd", strings.Join(strings.Fields(htmlToText("<p>a &amp; b</p><br>c<mx-reply>hidden</mx-reply><script>x()</script>d")), " "))
	assert.Equal(t, "visible hidden", strings.Join(strings.Fields(htmlToText("visible<mx-reply>hidden")), " "))
	assert.Equal(t, "visible hidden", strings.Join(strings.Fields(htmlToText("visible<mx-reply>hidden</style>")), " "))
	assert.Equal(t, "", htmlToText(""))
}

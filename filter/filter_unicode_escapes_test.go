package filter

import (
	"fmt"
	"strings"
	"testing"

	"github.com/matrix-org/policyserv/config"
	"github.com/matrix-org/policyserv/harms"
	"github.com/matrix-org/policyserv/internal"
	"github.com/matrix-org/policyserv/test"
	"github.com/stretchr/testify/assert"
)

func TestUnicodeEscapesFilter(t *testing.T) {
	cnf := &SetConfig{
		CommunityConfig: &config.CommunityConfig{
			UnicodeEscapesFilterMaxEscapes: internal.Pointer(10),
		},
		Groups: []*SetGroupConfig{{
			EnabledNames:          []string{UnicodeEscapesFilterName},
			CheckedContentClasses: []harms.ContentClass{harms.ContentClassNeutral}, // everything is neutral by default in the test
		}},
	}
	memStorage := test.NewMemoryStorage(t)
	defer memStorage.Close()
	ps := test.NewMemoryPubsub(t)
	defer ps.Close()
	set, err := NewSet(cnf, memStorage, ps, test.NewMatrixNotifier(t), nil)
	assert.NoError(t, err)
	assert.NotNil(t, set)

	spammyEvent1 := test.MustMakePDU(&test.BaseClientEvent{
		EventId: "$spam1",
		RoomId:  "!foo:example.org",
		Type:    "m.room.message",
		Content: map[string]any{
			"body": strings.Repeat("\\u0061", 10), // "a"
		},
	})
	spammyEvent2 := test.MustMakePDU(&test.BaseClientEvent{
		EventId: "$spam2",
		RoomId:  "!foo:example.org",
		Type:    "m.room.message",
		Content: map[string]any{
			"body": strings.Repeat("ℹ️", 10),
		},
	})
	spammyEvent3 := test.MustMakePDU(&test.BaseClientEvent{
		EventId: "$spam2",
		RoomId:  "!foo:example.org",
		Type:    "m.room.message",
		Content: map[string]any{
			"body": strings.Repeat("ℹ️\nwords\n", 10),
		},
	})
	spammyEvent4 := test.MustMakePDU(&test.BaseClientEvent{
		EventId: "$spam2",
		RoomId:  "!foo:example.org",
		Type:    "m.room.message",
		Content: map[string]any{
			"body": strings.Repeat("ℹ️⚠️ℹ️", 100), // going way over the limit to ensure it still matches
		},
	})
	spammyEvent5 := test.MustMakePDU(&test.BaseClientEvent{
		EventId: "$spam1",
		RoomId:  "!foo:example.org",
		Type:    "m.room.message",
		Content: map[string]any{
			"body": strings.Repeat("α", 10), // Greek "a"
		},
	})
	neutralEvent1 := test.MustMakePDU(&test.BaseClientEvent{
		EventId: "$neutral",
		RoomId:  "!foo:example.org",
		Type:    "m.room.message",
		Content: map[string]any{
			"body": strings.Repeat("α words", 9), // not enough unicodes
		},
	})
	neutralEvent2 := test.MustMakePDU(&test.BaseClientEvent{
		EventId: "$neutral",
		RoomId:  "!foo:example.org",
		Type:    "m.room.message",
		Content: map[string]any{
			"body": fmt.Sprintf("α %s hello", strings.Repeat("\n", 10)), // 10x newlines shouldn't count
		},
	})

	AssertCheckTextAndEvent(t, set, spammyEvent1, harms.ProhibitedContent(harms.SpamFlooding))
	AssertCheckTextAndEvent(t, set, spammyEvent2, harms.ProhibitedContent(harms.SpamFlooding))
	AssertCheckTextAndEvent(t, set, spammyEvent3, harms.ProhibitedContent(harms.SpamFlooding))
	AssertCheckTextAndEvent(t, set, spammyEvent4, harms.ProhibitedContent(harms.SpamFlooding))
	AssertCheckTextAndEvent(t, set, spammyEvent5, harms.ProhibitedContent(harms.SpamFlooding))
	AssertCheckTextAndEvent(t, set, neutralEvent1, harms.NeutralContent())
	AssertCheckTextAndEvent(t, set, neutralEvent2, harms.NeutralContent())
}

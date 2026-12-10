package tasks

import (
	"context"
	"log"
	"time"

	"github.com/matrix-org/gomatrixserverlib"
	"github.com/matrix-org/policyserv/config"
	"github.com/matrix-org/policyserv/storage"
	"github.com/tidwall/gjson"
)

func RedactOldEventJson(db storage.PersistentStorage, cnf *config.InstanceConfig) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()

	olderThan := time.Now().Add(-1 * (time.Hour * time.Duration(cnf.RedactEventJsonIntervalHours)))

	log.Printf("Getting unredacted events older than %s", olderThan)

	events, err := db.GetUnredactedEventResultsOlderThan(ctx, olderThan)
	if err != nil {
		log.Printf("Failed to get unredacted events older than %s: %v", olderThan, err)
		return
	}

	log.Printf("Redacting %d events older than %s", len(events), olderThan)

	for _, ev := range events {
		log.Printf("Redacting event %s", ev.EventId)
		roomId := gjson.GetBytes(ev.RawJson, "room_id").Str
		if roomId == "" {
			log.Printf("Assuming %s is already redacted - no room ID", ev.EventId)
			ev.RawJsonRedacted = true
			err = db.UpsertEventResult(ctx, ev)
			if err != nil {
				log.Printf("Failed to update event %s: %v", ev.EventId, err)
				continue
			}
			continue
		}

		room, err := db.GetRoom(ctx, roomId)
		if err != nil {
			log.Printf("Failed to get room %s: %v", roomId, err)
			continue
		}

		roomVer := gomatrixserverlib.MustGetRoomVersion(gomatrixserverlib.RoomVersion(room.RoomVersion))
		redacted, err := roomVer.RedactEventJSON(ev.RawJson)
		if err != nil {
			log.Printf("Failed to redact event %s: %v", ev.EventId, err)
			continue
		}

		ev.RawJson = redacted
		ev.RawJsonRedacted = true
		err = db.UpsertEventResult(ctx, ev)
		if err != nil {
			log.Printf("Failed to update event %s: %v", ev.EventId, err)
			continue
		}
	}

	log.Printf("Finished redacting events older than %s", olderThan)
}

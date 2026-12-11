package subscriptions

import (
	"io"
)

// Message defines a client's channel data.
type Message struct {
	// ruxbase: optional event id propagated for PostgreSQL WAL/cluster realtime ordering
	Id   string `json:"id,omitempty"`
	Name string `json:"name"`
	Data []byte `json:"data"`

	// ruxbase: qualification-only delivery provenance. It is never serialized by
	// WriteSSE, so the SSE wire format and the SDK-visible stream are unchanged.
	Provenance *Provenance `json:"-"`

	// ruxbase: opaque in-memory ordering key of the journal row of a live frame,
	// used by the reconnect gate. It is never serialized by WriteSSE.
	Order any `json:"-"`
}

// Provenance identifies where a message was produced. It is carried in memory
// from the replay/live producer to the SSE writer for the qualification observer.
type Provenance struct {
	Origin       string // "live" or "replay"
	Window       string // replay window id (replay only)
	JournalID    string // _realtime_events id (replay only)
	CollectionID string
	RecordID     string
	Op           string
	Seq          int64 // per-connection enqueue sequence, set by the observer
}

// WriteSSE writes the current message in a SSE format into the provided writer.
//
// For example, writing to a router.Event:
//
//	m := Message{Name: "users/create", Data: []byte{...}}
//	m.WriteSSE(e.Response, "yourEventId")
//	e.Flush()
func (m *Message) WriteSSE(w io.Writer, eventId string) error {
	id := m.Id
	if id == "" {
		id = eventId
	}

	parts := [][]byte{
		[]byte("id:" + id + "\n"),
		[]byte("event:" + m.Name + "\n"),
		[]byte("data:"),
		m.Data,
		[]byte("\n\n"),
	}

	for _, part := range parts {
		_, err := w.Write(part)
		if err != nil {
			return err
		}
	}

	return nil
}

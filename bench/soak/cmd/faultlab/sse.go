package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/journeys"
)

// runSSE connects, subscribes to one collection and prints every frame as a JSON line until -for elapses.
// It is a small probe for compatibility checks (for example resuming from a cursor written by an older binary).
func runSSE(args []string) error {
	fs := flag.NewFlagSet("sse", flag.ExitOnError)
	base := fs.String("base", "", "application URL")
	token := fs.String("token", "", "Authorization header value (empty: guest)")
	col := fs.String("collection", "", "collection to subscribe to")
	cursor := fs.String("cursor", "", "Last-Event-ID to resume from")
	dur := fs.Duration("for", 5*time.Second, "how long to listen")
	_ = fs.Parse(args)
	ctx, cancel := context.WithTimeout(context.Background(), *dur)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, *base+"/api/realtime", nil)
	if *cursor != "" {
		req.Header.Set("Last-Event-ID", *cursor)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("SSE returned HTTP %d", resp.StatusCode)
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	var id, event string
	var data []string
	var bindResult chan error
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			// Only a terminated SSE frame is an observation. A partial frame
			// at the end of the connection cannot earn compatibility credit.
			if len(data) > 0 {
				payload := strings.Join(data, "\n")
				if event == "PB_CONNECT" {
					var c struct {
						ClientID string `json:"clientId"`
					}
					if err := json.Unmarshal([]byte(payload), &c); err != nil || c.ClientID == "" || bindResult != nil {
						return fmt.Errorf("invalid or repeated PB_CONNECT")
					}
					bindResult = make(chan error, 1)
					go func(clientID string, result chan<- error) {
						st, _, err := journeys.DoJSON(ctx, http.DefaultClient, http.MethodPost, *base+"/api/realtime", *token, map[string]any{"clientId": clientID, "subscriptions": []string{*col}})
						if err == nil && st != http.StatusNoContent {
							err = fmt.Errorf("subscription returned HTTP %d", st)
						}
						result <- err
					}(c.ClientID, bindResult)
				}
				raw, err := json.Marshal(map[string]string{"id": id, "event": event, "data": payload})
				if err != nil {
					return err
				}
				fmt.Println(string(raw))
			}
			id, event, data = "", "", nil
			continue
		}
		f, v, _ := strings.Cut(line, ":")
		v = strings.TrimPrefix(v, " ")
		switch f {
		case "id":
			id = v
		case "event":
			event = v
		case "data":
			data = append(data, v)
		}
	}
	if ctx.Err() == nil {
		if err := sc.Err(); err != nil {
			return err
		}
		return fmt.Errorf("SSE closed before the observation interval ended")
	}
	if bindResult == nil {
		return fmt.Errorf("SSE never established a subscription")
	}
	if err := <-bindResult; err != nil {
		return fmt.Errorf("SSE subscription failed: %w", err)
	}
	fmt.Println(`{"bind":204}`)
	return nil
}

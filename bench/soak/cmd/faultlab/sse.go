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
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	var id, event string
	for sc.Scan() {
		line := sc.Text()
		f, v, _ := strings.Cut(line, ":")
		v = strings.TrimPrefix(v, " ")
		switch f {
		case "id":
			id = v
		case "event":
			event = v
		case "data":
			if event == "PB_CONNECT" {
				var c struct {
					ClientID string `json:"clientId"`
				}
				_ = json.Unmarshal([]byte(v), &c)
				go func() {
					st, _, err := journeys.DoJSON(ctx, http.DefaultClient, http.MethodPost, *base+"/api/realtime", *token, map[string]any{"clientId": c.ClientID, "subscriptions": []string{*col}})
					fmt.Printf("{\"bind\":%d,\"err\":%q}\n", st, fmt.Sprint(err))
				}()
			}
			if len(v) > 400 {
				v = v[:400]
			}
			raw, _ := json.Marshal(map[string]string{"id": id, "event": event, "data": v})
			fmt.Println(string(raw))
			id, event = "", ""
		}
	}
	return nil
}

package apis

import (
	"slices"
	"strings"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

// realtimeSubscriptionTopics are subscription keys that share prefixes with each other, an options
// suffix and a wildcard topic. They pin which topics a prefix lookup returns at the topic boundary.
var realtimeSubscriptionTopics = []string{
	"posts",
	"posts?",
	"posts/ab",
	"posts/abc",
	"posts/abc?",
	`posts/abc?options={"query":{"a":"1"}}`,
	"posts/abcd?",
	"posts/*?",
	"postsx?",
	"x/posts?",
}

// subscriptionPrefixCandidates covers every boundary of each topic: the prefixes that end before,
// exactly at, and after the implicit "?" that terminates the topic name.
func subscriptionPrefixCandidates() []string {
	out := []string{"", "p", "posts/", "x"}
	for _, topic := range realtimeSubscriptionTopics {
		for _, base := range []string{topic + "?", topic + "?z"} {
			for n := 0; n <= len(base); n++ {
				out = append(out, base[:n])
			}
		}
		out = append(out, topic+"??", topic+"?z?")
	}
	return out
}

func sortedSubscriptionKeys(subs map[string]subscriptions.SubscriptionOptions) []string {
	keys := make([]string, 0, len(subs))
	for key := range subs {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// The reference rule: a topic matches a prefix when the prefix is a prefix of the topic followed by "?".
func referenceSubscriptionMatch(prefix string) []string {
	var want []string
	for _, topic := range realtimeSubscriptionTopics {
		if strings.HasPrefix(topic+"?", prefix) {
			want = append(want, topic)
		}
	}
	slices.Sort(want)
	return want
}

func TestRealtimeSubscriptionPrefixMatchIsExact(t *testing.T) {
	client := subscriptions.NewDefaultClient()
	client.Subscribe(realtimeSubscriptionTopics...)

	for _, prefix := range subscriptionPrefixCandidates() {
		got := sortedSubscriptionKeys(client.Subscriptions(prefix))
		if want := referenceSubscriptionMatch(prefix); !slices.Equal(got, want) {
			t.Fatalf("Subscriptions(%q) = %q, want %q", prefix, got, want)
		}
	}

	exact := sortedSubscriptionKeys(client.Subscriptions("posts/abc?"))
	wantExact := []string{"posts/abc", "posts/abc?", `posts/abc?options={"query":{"a":"1"}}`}
	slices.Sort(wantExact)
	if !slices.Equal(exact, wantExact) {
		t.Fatalf("boundary topic lookup = %q, want %q", exact, wantExact)
	}
	if got := sortedSubscriptionKeys(client.Subscriptions("posts?", "x/posts?")); !slices.Equal(got, []string{"posts", "posts?", "x/posts?"}) {
		t.Fatalf("union lookup = %q", got)
	}
}

// drainSubscriptionFrames returns the subscription name of every queued frame, checking that each
// frame carries the cursor it was released with.
func drainSubscriptionFrames(t *testing.T, c subscriptions.Client, cursor string) []string {
	t.Helper()
	var names []string
	for {
		select {
		case msg := <-c.Channel():
			if msg.Id != cursor {
				t.Fatalf("frame %q carries cursor %q, want %q", msg.Name, msg.Id, cursor)
			}
			names = append(names, msg.Name)
		default:
			slices.Sort(names)
			return names
		}
	}
}

// A record reaches exactly the clients with a matching subscription, once per matching subscription,
// and keeps the cursor of the journal row it was released with.
func TestRealtimeRecordDeliveryReachesOnlyMatchingSubscriptions(t *testing.T) {
	app := core.NewBaseApp(core.BaseAppConfig{})
	public := ""
	col := core.NewBaseCollection("fanout_items")
	col.ListRule = &public
	col.ViewRule = &public
	record := core.NewRecord(col)
	record.Id = "fanoutrec00001"

	cases := []struct {
		name          string
		subscriptions []string
		wantFrames    []string
	}{
		{"list", []string{"fanout_items/*"}, []string{"fanout_items/*"}},
		{"view", []string{"fanout_items/fanoutrec00001"}, []string{"fanout_items/fanoutrec00001"}},
		{"both", []string{"fanout_items/*", "fanout_items/fanoutrec00001"}, []string{"fanout_items/*", "fanout_items/fanoutrec00001"}},
		{"deprecated", []string{"fanout_items"}, []string{"fanout_items"}},
		{"foreign", []string{"other_items/*"}, nil},
		{"other-record", []string{"fanout_items/otherrec"}, nil},
	}
	clients := make([]*subscriptions.DefaultClient, len(cases))
	for i, tc := range cases {
		clients[i] = subscriptions.NewDefaultClient()
		clients[i].Subscribe(tc.subscriptions...)
		app.SubscriptionsBroker().Register(clients[i])
	}

	const cursor = "1700000000000_j.fanoutcursor"
	canAccess := func(r *core.Record, info *core.RequestInfo, rule *string) (bool, error) {
		return realtimeCheckRecordAccess(app, r, info, rule)
	}
	delivery, err := realtimeRecordDeliverer(app, "create", record, false, canAccess, cursor, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := realtimeFanOut(app, []realtimeClientDelivery{delivery}, true); err != nil {
		t.Fatal(err)
	}

	for i, tc := range cases {
		got := drainSubscriptionFrames(t, clients[i], cursor)
		want := slices.Clone(tc.wantFrames)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Fatalf("client %q received %q, want %q", tc.name, got, want)
		}
	}
}

func TestRealtimeClientHasPrefixNeedsAPrefix(t *testing.T) {
	client := subscriptions.NewDefaultClient()
	client.Subscribe("posts?")

	// An empty prefix list must match nothing; a bare union lookup would return every subscription.
	if realtimeClientHasPrefix(client, nil) {
		t.Fatal("an empty prefix list must not match any subscription")
	}
	if !realtimeClientHasPrefix(client, []string{"posts"}) {
		t.Fatal("expected the posts subscription to match its prefix")
	}
	if realtimeClientHasPrefix(client, []string{"x"}) {
		t.Fatal("expected no match for an unrelated prefix")
	}
}

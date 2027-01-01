package evidence

import (
	"crypto/rand"
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// A synthetic IX branch with two observations for each 1 KiB transfer.
// Include realistic unique sessions and source ports. Exclude fixture
// generation and database creation from the timer.
func observations(n int, at int64) []Row {
	rows := make([]Row, n)
	var session string
	for i := range rows {
		if i%2 == 0 {
			session = rand.Text()
		}
		peer, port := fmt.Sprint(30000+i/2), fmt.Sprint(40000+i/2)
		event := &spec.ConnectionEvent{Session: session, Phase: "open", Start: at, At: at, Revision: 2, Listener: "route-123456", Branch: "ix-a", Protocol: "tcp", Peer: "192.0.2.8:" + peer, Local: "192.0.2.5:22000", Outbound: "192.0.2.6:" + port, Remote: "192.0.2.9:22001"}
		if i%2 == 1 {
			event.Phase = "closed"
			event.Last = at + 1
			event.At = at + 2
			event.Up = 1024
			event.Down = 1024
		}
		rows[i] = Row{Kind: "connection", At: at, Until: event.At, Node: "front", Received: at + 300, Role: "entry", Driver: "native", Revision: 2, Event: event, Paths: []Path{{
			Entry: "front", Public: "192.0.2.5:22000", Service: "bench-service-0001", Label: "Native IX audit benchmark", Template: "bench-template", Protocol: "tcp", Target: "192.0.2.10:23000", IX: "ix-a", IXEndpoint: "192.0.2.9:22001", Account: "customer",
		}}}
	}
	return rows
}
func BenchmarkArchiveBatch(b *testing.B) {
	const size = 256
	a, e := Open(b.TempDir(), "bench")
	if e != nil {
		b.Fatal(e)
	}
	defer a.Close()
	at := time.Now().UnixMilli()
	example := observations(size, at)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		for j := 0; j < size; j += 2 {
			session := rand.Text()
			for _, v := range example[j : j+2] {
				v.Event.Session = session
				v.Event.Peer = "192.0.2.8:" + strconv.Itoa(1024+((i*size+j)/2)%64000)
				v.Event.Outbound = "192.0.2.6:" + strconv.Itoa(1024+((i*size+j)/2+5000)%64000)
			}
		}
		b.StartTimer()
		if e := a.Append("n/"+strconv.Itoa(i), []byte("content"), example); e != nil {
			b.Fatal(e)
		}
	}
	b.StopTimer()
	var bytes int64
	if e := a.QueryRow("SELECT (page_count-freelist_count)*page_size FROM pragma_page_count,pragma_freelist_count,pragma_page_size").Scan(&bytes); e != nil {
		b.Fatal(e)
	}
	b.ReportMetric(float64(bytes)/float64(size*b.N), "bytes/event")
	b.ReportMetric(float64(size*b.N)/b.Elapsed().Seconds(), "events/s")
}

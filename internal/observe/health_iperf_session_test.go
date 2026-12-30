package observe

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Exercise the exact gate with a local installed client. This harness
// constructs a loopback listener directly, never changes production
// permissions, and never binds to an interface or uses a remote host.
func TestIperfLoopbackClient(t *testing.T) {
	if os.Getenv("HOPAXIS_TEST_LOOP_IPERF") != "1" {
		t.Skip("requires installed iperf3 and loopback test opt-in")
	}
	bin, err := exec.LookPath("iperf3")
	if err != nil {
		t.Fatal(err)
	}
	for _, stop := range []bool{false, true} {
		t.Run(map[bool]string{false: "receipt", true: "stop"}[stop], func(t *testing.T) {
			ln, e := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if e != nil {
				t.Fatal(e)
			}
			defer ln.Close()
			port := ln.Addr().(*net.TCPAddr).Port
			permit := spec.HealthIperf{Client: "127.0.0.1", Address: "127.0.0.1", Port: port, Seconds: 15, MiB: 4, Mbps: 6}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			done := make(chan spec.HealthResult, 1)
			go func() {
				done <- iperfSession(ctx, ln, permit, bin, (*exec.Cmd).Run, func(r spec.HealthResult) {
					if stop {
						cancel()
					}
				})
			}()
			clientCtx, end := context.WithTimeout(t.Context(), 12*time.Second)
			defer end()
			cmd := exec.CommandContext(clientCtx, bin, "-4", "-c", "127.0.0.1", "-p", strconv.Itoa(port), "-P", "1", "-t", "2", "-l", "16K", "-b", "6M", "-J")
			raw, err := cmd.Output()
			actual := <-done
			if stop {
				if ctx.Err() != context.Canceled || actual.State == "ok" {
					t.Fatalf("stop failed: %+v", actual)
				}
			} else {
				var data struct {
					End struct {
						Received struct {
							Bytes int64 `json:"bytes"`
						} `json:"sum_received"`
					} `json:"end"`
				}
				if err != nil || json.Unmarshal(raw, &data) != nil || actual.State != "ok" || actual.Bytes != data.End.Received.Bytes || actual.Bytes < 1<<20 || actual.Bytes > 4<<20 {
					t.Fatalf("client: %v, receiver: %+v, output: %.500s", err, actual, raw)
				}
				t.Logf("matched receipt %d B, %d ms", actual.Bytes, actual.DurationMS)
			}
			retry, err := net.Listen("tcp4", ln.Addr().String())
			if err != nil {
				t.Fatal("listener not released", err)
			}
			retry.Close()
		})
	}
}

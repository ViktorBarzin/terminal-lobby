package inboxwire

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestSendRequestValidate(t *testing.T) {
	ok := SendRequest{Kind: KindNew, To: "ivan", Text: "hi", Thread: "30e14697-f233-4685-ab07-1a9453e1b622"}
	cases := []struct {
		name   string
		mutate func(*SendRequest)
		want   Reason // "" = valid
	}{
		{"send.text-and-files: a new send with text, recipient and thread is valid", func(*SendRequest) {}, ""},
		{"send.text-and-files: a reply with a token and no recipient is valid", func(r *SendRequest) { r.Kind, r.To, r.Token = KindReply, "", "a.b" }, ""},
		{"send.from-t3-thread-only: an empty thread is refused as not_t3_thread", func(r *SendRequest) { r.Thread = "" }, ReasonNotT3Thread},
		{"send.from-t3-thread-only: a thread with a slash is a bad request", func(r *SendRequest) { r.Thread = "a/b" }, ReasonBadRequest},
		{"send.from-t3-thread-only: a thread over 200 bytes is a bad request", func(r *SendRequest) { r.Thread = strings.Repeat("a", 201) }, ReasonBadRequest},
		{"send.from-t3-thread-only: a thread of exactly 200 safe bytes is valid", func(r *SendRequest) { r.Thread = strings.Repeat("a:_-Z9", 33) + "ab" }, ""},
		{"send.text-and-files: empty text is a bad request", func(r *SendRequest) { r.Text = "" }, ReasonBadRequest},
		{"send.text-and-files: text of exactly 64 KiB is valid", func(r *SendRequest) { r.Text = strings.Repeat("x", MaxTextBytes) }, ""},
		{"send.text-and-files: text over 64 KiB is too_large", func(r *SendRequest) { r.Text = strings.Repeat("x", MaxTextBytes+1) }, ReasonTooLarge},
		{"send.text-and-files: an unknown kind is a bad request", func(r *SendRequest) { r.Kind = "forward" }, ReasonBadRequest},
		{"send.text-and-files: a new send without a recipient is a bad request", func(r *SendRequest) { r.To = "" }, ReasonBadRequest},
		{"send.text-and-files: a new send with a token is a bad request", func(r *SendRequest) { r.Token = "a.b" }, ReasonBadRequest},
		{"reply.from-any-own-thread: a reply without a token is a bad request", func(r *SendRequest) { r.Kind, r.To = KindReply, "" }, ReasonBadRequest},
		{"reply.follows-last-speaker: a reply naming a recipient is a bad request", func(r *SendRequest) { r.Kind, r.Token = KindReply, "a.b" }, ReasonBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := ok
			tc.mutate(&r)
			err := r.Validate()
			if tc.want == "" {
				if err != nil {
					t.Fatalf("Validate() = %v, want nil", err)
				}
				return
			}
			var ref *Refusal
			if !errors.As(err, &ref) {
				t.Fatalf("Validate() = %v, want *Refusal", err)
			}
			if ref.Reason != tc.want {
				t.Fatalf("reason = %q, want %q", ref.Reason, tc.want)
			}
			if ref.Message == "" {
				t.Fatal("refusal has no message for the agent")
			}
		})
	}
}

func TestRefusalResultAndStatus(t *testing.T) {
	t.Run("rate.new-conversations: a refusal becomes a refused result with retry_after_s", func(t *testing.T) {
		r := Refuse(ReasonRateLimited, "wait %d seconds", 60)
		r.RetryAfterS = 60
		res := r.Result()
		if res.Status != StatusRefused || res.Reason != ReasonRateLimited || res.Message != "wait 60 seconds" || res.RetryAfterS != 60 {
			t.Fatalf("Result() = %+v", res)
		}
		if !strings.Contains(r.Error(), "rate_limited") || !strings.Contains(r.Error(), "wait 60 seconds") {
			t.Fatalf("Error() = %q", r.Error())
		}
	})
	cases := []struct {
		name string
		res  Result
		want int
	}{
		{"send.text-and-files: delivered is 200", Result{Status: StatusDelivered, Thread: "ivan/t1"}, http.StatusOK},
		{"send.fail-fast-offline: offline is 503", Result{Status: StatusRefused, Reason: ReasonOffline}, http.StatusServiceUnavailable},
		{"send.text-and-files: too_large is 413", Result{Status: StatusRefused, Reason: ReasonTooLarge}, http.StatusRequestEntityTooLarge},
		{"loop.cap-six: a rule refusal is 422", Result{Status: StatusRefused, Reason: ReasonLoopCap}, http.StatusUnprocessableEntity},
		{"reply.from-any-own-thread: bad_token is 422", Result{Status: StatusRefused, Reason: ReasonBadToken}, http.StatusUnprocessableEntity},
		{"send.text-and-files: bad_request is 422", Result{Status: StatusRefused, Reason: ReasonBadRequest}, http.StatusUnprocessableEntity},
		{"inbox.no-new-from-supervised: supervised_no_new is 422", Result{Status: StatusRefused, Reason: ReasonSupervisedNoNew}, http.StatusUnprocessableEntity},
		{"send.fail-fast-offline: busy_no_files is 409, not offline's 503", Result{Status: StatusRefused, Reason: ReasonBusyNoFiles}, http.StatusConflict},
		{"send.fail-fast-offline: maybe_delivered is 202, not offline's 503", Result{Status: StatusMaybeDelivered, Message: "may have arrived"}, http.StatusAccepted},
		{"send.fail-fast-offline: delivery_failed is 502, not offline's 503", Result{Status: StatusRefused, Reason: ReasonDeliveryFailed}, http.StatusBadGateway},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := HTTPStatus(tc.res); got != tc.want {
				t.Fatalf("HTTPStatus = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestReasonCodes(t *testing.T) {
	// The wire strings are the contract (data-model.md, Send result).
	cases := []struct {
		name string
		got  string
		want string
	}{
		{"inbox.no-new-from-supervised: the reason code is supervised_no_new", string(ReasonSupervisedNoNew), "supervised_no_new"},
		{"send.fail-fast-offline: a busy target with files is busy_no_files", string(ReasonBusyNoFiles), "busy_no_files"},
		{"send.fail-fast-offline: an unknown outcome is status maybe_delivered", StatusMaybeDelivered, "maybe_delivered"},
		{"send.fail-fast-offline: a T3 that answered and then failed is delivery_failed", string(ReasonDeliveryFailed), "delivery_failed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.got != tc.want {
				t.Fatalf("code = %q, want %q", tc.got, tc.want)
			}
		})
	}
}

func TestAddress(t *testing.T) {
	t.Run("reply.follows-last-speaker: String and ParseAddress round trip", func(t *testing.T) {
		a := Address{User: "wizard", Thread: "30e14697-f233"}
		if a.String() != "wizard/30e14697-f233" {
			t.Fatalf("String() = %q", a.String())
		}
		got, err := ParseAddress(a.String())
		if err != nil || got != a {
			t.Fatalf("ParseAddress = %+v, %v", got, err)
		}
	})
	t.Run("reply.follows-last-speaker: splits on the first slash", func(t *testing.T) {
		got, err := ParseAddress("u/a/b")
		if err != nil || got != (Address{"u", "a/b"}) {
			t.Fatalf("ParseAddress = %+v, %v", got, err)
		}
	})
	for _, bad := range []string{"", "wizard", "/t", "wizard/"} {
		t.Run("reply.follows-last-speaker: rejects "+bad, func(t *testing.T) {
			if _, err := ParseAddress(bad); err == nil {
				t.Fatalf("ParseAddress(%q) = nil error", bad)
			}
		})
	}
}

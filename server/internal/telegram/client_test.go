package telegram

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestClientDeliveryMethods(t *testing.T) {
	var (
		mu      sync.Mutex
		methods []string
		bodies  []string
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
		method := parts[len(parts)-1]

		mu.Lock()
		methods = append(methods, method)
		mu.Unlock()

		switch method {
		case "getMe":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"result": map[string]any{
					"id":       42,
					"is_bot":   true,
					"username": "NotifyMeTestBot",
				},
			})
		case "sendMessage":
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			bodies = append(bodies, req["text"].(string))
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{}})
		case "sendPhoto", "sendMediaGroup", "sendDocument":
			if err := r.ParseMultipartForm(4 << 20); err != nil {
				t.Errorf("failed parsing multipart for %s: %v", method, err)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := NewClient("secret-token").WithBaseURL(srv.URL)
	ctx := context.Background()

	me, err := client.GetMe(ctx)
	if err != nil {
		t.Fatalf("GetMe failed: %v", err)
	}
	if me.Username != "NotifyMeTestBot" {
		t.Fatalf("unexpected bot username %q", me.Username)
	}

	// Text-only longer than 4096 runes splits into 2 sendMessage calls.
	longText := strings.Repeat("a", 5000)
	if err := client.SendNotification(ctx, 123, longText, nil); err != nil {
		t.Fatalf("SendNotification long text failed: %v", err)
	}

	// Single photo with caption > 1024 runes sends photo then text message.
	photo := PhotoAttachment{Filename: "plot.png", ContentType: "image/png", Data: []byte("fakepng")}
	longCaption := strings.Repeat("b", 1200)
	if err := client.SendNotification(ctx, 123, longCaption, []PhotoAttachment{photo}); err != nil {
		t.Fatalf("SendNotification single photo overflow failed: %v", err)
	}

	// Two photos with short caption uses sendMediaGroup.
	if err := client.SendNotification(ctx, 123, "Two charts", []PhotoAttachment{photo, photo}); err != nil {
		t.Fatalf("SendNotification media group failed: %v", err)
	}

	// SendDocument succeeds.
	if err := client.SendDocument(ctx, 123, "notifyme.conf", []byte("API_KEY=nm_1\n"), "config"); err != nil {
		t.Fatalf("SendDocument failed: %v", err)
	}

	wantOrder := []string{"getMe", "sendMessage", "sendMessage", "sendPhoto", "sendMessage", "sendMediaGroup", "sendDocument"}
	if len(methods) != len(wantOrder) {
		t.Fatalf("unexpected method call count: got %v want %v", methods, wantOrder)
	}
	for i := range wantOrder {
		if methods[i] != wantOrder[i] {
			t.Errorf("call %d: got %q want %q", i, methods[i], wantOrder[i])
		}
	}
	if len(bodies) != 3 || len(bodies[0])+len(bodies[1]) != 5000 {
		t.Errorf("unexpected text chunks: count=%d", len(bodies))
	}
}

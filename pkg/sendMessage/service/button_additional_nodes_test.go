package send_service

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	waBinary "go.mau.fi/whatsmeow/binary"
)

func TestBuildButtonMessageUsesTopLevelNativeFlow(t *testing.T) {
	tests := []struct {
		name       string
		number     string
		buttons    []Button
		wantNames  []string
		wantParams []map[string]string
	}{
		{
			name:       "reply in a group",
			number:     "120363000000000000@g.us",
			buttons:    []Button{{Type: "reply", Id: `option-"1"`, DisplayText: `Say "yes"`}},
			wantNames:  []string{"quick_reply"},
			wantParams: []map[string]string{{"id": `option-"1"`, "display_text": `Say "yes"`}},
		},
		{
			name:   "actions in a direct chat",
			number: "5511999999999@s.whatsapp.net",
			buttons: []Button{
				{Type: "url", DisplayText: "Visit", URL: "https://example.com/?a=1&b=2"},
				{Type: "copy", DisplayText: "Copy", Id: "copy-id", CopyCode: "test-code"},
				{Type: "call", DisplayText: "Call", PhoneNumber: "+5511999999999"},
			},
			wantNames: []string{"cta_url", "cta_copy", "cta_call"},
			wantParams: []map[string]string{
				{"display_text": "Visit", "url": "https://example.com/?a=1&b=2", "merchant_url": "https://example.com/?a=1&b=2"},
				{"display_text": "Copy", "id": "copy-id", "copy_code": "test-code"},
				{"display_text": "Call", "phone_number": "+5511999999999"},
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			msg, nodes, err := buildButtonMessage(&ButtonStruct{
				Number: test.number, Title: "Help", Description: "Pick an option", Footer: "Test",
				Buttons: test.buttons,
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
			interactive := msg.GetInteractiveMessage()
			if interactive == nil || msg.GetDocumentWithCaptionMessage() != nil {
				t.Fatal("buttons must be in the top-level interactive message")
			}
			if interactive.GetBody().GetText() != "*Help*\n\nPick an option" || interactive.GetFooter().GetText() != "Test" ||
				interactive.GetContextInfo() == nil || interactive.GetHeader() != nil {
				t.Fatalf("unexpected interactive message: %v", interactive)
			}
			buttons := interactive.GetNativeFlowMessage().GetButtons()
			if len(buttons) != len(test.wantNames) {
				t.Fatalf("got %d buttons, want %d", len(buttons), len(test.wantNames))
			}
			for i, button := range buttons {
				if button.GetName() != test.wantNames[i] {
					t.Errorf("button %d name = %q, want %q", i, button.GetName(), test.wantNames[i])
				}
				var params map[string]string
				if err := json.Unmarshal([]byte(button.GetButtonParamsJSON()), &params); err != nil {
					t.Fatal(err)
				}
				for key, want := range test.wantParams[i] {
					if params[key] != want {
						t.Errorf("button %d param %s = %q, want %q", i, key, params[key], want)
					}
				}
			}
			if test.buttons[0].Type == "reply" {
				checkQuickReplyBizNode(t, nodes)
			} else {
				checkButtonNodes(t, nodes, "mixed", "9", true)
			}
		})
	}
}

func TestBuildReplyButtonDirectChatUsesCompleteBizMetadata(t *testing.T) {
	_, nodes, err := buildButtonMessage(&ButtonStruct{
		Number:  "5511999999999@s.whatsapp.net",
		Buttons: []Button{{Type: "reply", DisplayText: "Yes", Id: "yes"}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkQuickReplyBizNode(t, nodes)
}

func checkQuickReplyBizNode(t *testing.T, nodes []waBinary.Node) {
	t.Helper()
	if len(nodes) != 1 || nodes[0].Tag != "biz" {
		t.Fatalf("quick reply must carry exactly one biz node, got %#v", nodes)
	}
	biz := nodes[0]
	if biz.Attrs["actual_actors"] != "2" || biz.Attrs["host_storage"] != "2" {
		t.Fatalf("unexpected quick-reply biz attributes: %#v", biz.Attrs)
	}
	ts, _ := biz.Attrs["privacy_mode_ts"].(string)
	seconds, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || time.Since(time.Unix(seconds, 0)).Abs() > time.Minute {
		t.Fatalf("unexpected privacy_mode_ts: %q", ts)
	}
	children := biz.GetChildren()
	if len(children) != 2 {
		t.Fatalf("expected interactive and quality_control nodes, got %#v", children)
	}
	checkButtonNodes(t, []waBinary.Node{{Tag: "biz", Content: children[:1]}}, "mixed", "9", false)
	quality := children[1]
	decisionID, _ := quality.Attrs["decision_id"].(string)
	id, err := hex.DecodeString(decisionID)
	decision := quality.GetChildren()
	if quality.Tag != "quality_control" || quality.Attrs["source_type"] != "third_party" || err != nil || len(id) != 20 ||
		len(decision) != 1 || decision[0].Tag != "decision_source" || decision[0].Attrs["value"] != "df" {
		t.Fatalf("unexpected quick-reply quality_control: %#v", quality)
	}
}

func TestBuildButtonMessagePreservesPixPayment(t *testing.T) {
	msg, nodes, err := buildButtonMessage(&ButtonStruct{
		Number: "5511999999999@s.whatsapp.net", Title: "Payment",
		Buttons: []Button{{Type: "pix", Currency: "BRL", Name: "Test", KeyType: "random", Key: "sample-key"}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	interactive := msg.GetDocumentWithCaptionMessage().GetMessage().GetInteractiveMessage()
	if interactive == nil || msg.GetInteractiveMessage() != nil || len(msg.GetMessageContextInfo().GetMessageSecret()) != 32 {
		t.Fatal("Pix must keep the document wrapper and message secret")
	}
	flow := interactive.GetNativeFlowMessage()
	if flow.GetMessageVersion() != 1 || flow.GetMessageParamsJSON() != `{"native_flow_name":"order_details","version":1}` ||
		interactive.GetBody().GetText() != "Payment" || len(flow.GetButtons()) != 1 {
		t.Fatalf("unexpected Pix message: %v", interactive)
	}
	button := flow.GetButtons()[0]
	var params struct {
		Currency string `json:"currency"`
		Settings []struct {
			Type string `json:"type"`
			Code struct {
				Key     string `json:"key"`
				KeyType string `json:"key_type"`
			} `json:"pix_static_code"`
		} `json:"payment_settings"`
	}
	if err := json.Unmarshal([]byte(button.GetButtonParamsJSON()), &params); err != nil {
		t.Fatal(err)
	}
	if button.GetName() != "payment_info" || params.Currency != "BRL" || len(params.Settings) != 1 ||
		params.Settings[0].Type != "pix_static_code" || params.Settings[0].Code.Key != "sample-key" || params.Settings[0].Code.KeyType != "EVP" {
		t.Fatalf("unexpected Pix button: %v", button)
	}
	checkButtonNodes(t, nodes, "payment_info", "1", true)
}

func TestBuildButtonMessagePreservesReplyMedia(t *testing.T) {
	image := encodePNG(t, 10, 20)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/image" {
			_, _ = w.Write(image)
			return
		}
		_, _ = w.Write([]byte("video"))
	}))
	defer server.Close()

	tests := []struct {
		name     string
		imageURL string
		videoURL string
		wantType whatsmeow.MediaType
	}{
		{name: "image preferred", imageURL: server.URL + "/image", videoURL: server.URL + "/video", wantType: whatsmeow.MediaImage},
		{name: "video", videoURL: server.URL + "/video", wantType: whatsmeow.MediaVideo},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			msg, _, err := buildButtonMessage(&ButtonStruct{
				Buttons:  []Button{{Type: "reply", Id: "yes", DisplayText: "Yes"}},
				ImageUrl: test.imageURL, VideoUrl: test.videoURL,
			}, func(_ context.Context, _ []byte, mediaType whatsmeow.MediaType) (whatsmeow.UploadResponse, error) {
				if mediaType != test.wantType {
					t.Errorf("upload type = %s, want %s", mediaType, test.wantType)
				}
				return whatsmeow.UploadResponse{URL: "https://example.com/upload", DirectPath: "/upload"}, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			header := msg.GetInteractiveMessage().GetHeader()
			if !header.GetHasMediaAttachment() {
				t.Fatal("expected a media header")
			}
			if test.wantType == whatsmeow.MediaImage {
				m := header.GetImageMessage()
				if m.GetDirectPath() != "/upload" || m.GetWidth() != 10 || m.GetHeight() != 20 || len(m.GetJPEGThumbnail()) == 0 {
					t.Fatalf("unexpected image header: %v", m)
				}
			} else {
				m := header.GetVideoMessage()
				if m.GetDirectPath() != "/upload" || m.GetFileLength() != 5 || m.GetMimetype() != "video/mp4" {
					t.Fatalf("unexpected video header: %v", m)
				}
			}
		})
	}
}

func TestBuildButtonMessageRejectsInvalidCombinations(t *testing.T) {
	for name, buttons := range map[string][]Button{
		"four replies":  {{Type: "reply"}, {Type: "reply"}, {Type: "reply"}, {Type: "reply"}},
		"reply and CTA": {{Type: "reply"}, {Type: "url"}},
		"Pix and reply": {{Type: "pix"}, {Type: "reply"}},
	} {
		t.Run(name, func(t *testing.T) {
			if msg, nodes, err := buildButtonMessage(&ButtonStruct{Buttons: buttons}, nil); err == nil || msg != nil || nodes != nil {
				t.Fatal("invalid combination produced a message")
			}
		})
	}
}

func checkButtonNodes(t *testing.T, nodes []waBinary.Node, flowName, flowVersion string, wantBot bool) {
	t.Helper()
	wantLength := 1
	if wantBot {
		wantLength = 2
	}
	if len(nodes) != wantLength || nodes[0].Tag != "biz" {
		t.Fatalf("unexpected button nodes: %#v", nodes)
	}
	interactive := nodes[0].GetChildren()
	if len(interactive) != 1 || interactive[0].Tag != "interactive" ||
		interactive[0].Attrs["type"] != "native_flow" || interactive[0].Attrs["v"] != "1" {
		t.Fatalf("unexpected interactive node: %#v", interactive)
	}
	flow := interactive[0].GetChildren()
	if len(flow) != 1 || flow[0].Tag != "native_flow" || flow[0].Attrs["name"] != flowName || flow[0].Attrs["v"] != flowVersion {
		t.Fatalf("unexpected native-flow node: %#v", flow)
	}
	if wantBot && (nodes[1].Tag != "bot" || nodes[1].Attrs["biz_bot"] != "1") {
		t.Fatalf("unexpected bot node: %#v", nodes[1])
	}
}

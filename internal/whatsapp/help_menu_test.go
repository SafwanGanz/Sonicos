package whatsapp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
	_ "github.com/SafwanGanz/Sonicos/internal/plugins"
	"github.com/polymorfa/hypermeow/proto/waE2E"
	"github.com/polymorfa/hypermeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestHelpMenuAndButton(t *testing.T) {
	registry, err := command.Default()
	if err != nil {
		t.Fatal(err)
	}
	prefix := command.CurrentPrefix()
	dispatch := func(m command.Message) command.Reply {
		t.Helper()
		var reply command.Reply
		ok, err := registry.Dispatch(t.Context(), prefix, m, func(_ context.Context, r command.Reply) error { reply = r; return nil })
		if !ok || err != nil {
			t.Fatalf("dispatch: %v, %v", ok, err)
		}
		return reply
	}
	overview := dispatch(command.Message{Text: prefix + "help", SenderName: "Member"})
	if overview.Image == nil || len(overview.Image.Data) == 0 {
		t.Fatal("missing help image")
	}
	msg, err := buildHelpMenu(overview.Image.HelpMenuBody, &waE2E.ImageMessage{JPEGThumbnail: overview.Image.Thumb})
	if err != nil {
		t.Fatal(err)
	}
	menu := msg.GetInteractiveMessage()
	if menu.GetFooter().GetText() != "SONICOS" || len(menu.GetHeader().GetImageMessage().GetJPEGThumbnail()) == 0 || !menu.GetHeader().GetHasMediaAttachment() || strings.Contains(menu.GetBody().GetText(), "_SONICOS_") {
		t.Fatal("invalid interactive card")
	}
	buttons := menu.GetNativeFlowMessage().GetButtons()
	if len(buttons) != 1 {
		t.Fatal("missing menu button")
	}
	var button struct {
		ID          string
		DisplayText string `json:"display_text"`
	}
	if err = json.Unmarshal([]byte(buttons[0].GetButtonParamsJSON()), &button); err != nil || button.DisplayText != "View all commands" {
		t.Fatal("invalid help button")
	}
	params, _ := json.Marshal(map[string]string{"id": button.ID})
	flow := &waE2E.InteractiveResponseMessage_NativeFlowResponseMessage{Name: buttons[0].Name, ParamsJSON: proto.String(string(params))}
	tap := &waE2E.Message{InteractiveResponseMessage: &waE2E.InteractiveResponseMessage{InteractiveResponseMessage: &waE2E.InteractiveResponseMessage_NativeFlowResponseMessage_{NativeFlowResponseMessage: flow}}}
	incoming, ok := DecodeMessage(nil, &events.Message{Message: tap})
	if !ok || incoming.Text != prefix+"help index" {
		t.Fatal("tap did not decode")
	}
	if index := dispatch(incoming); index.Image != nil || !strings.Contains(index.Text, "`"+prefix+"antiraid`") {
		t.Fatal("button did not open the full directory")
	}
	flow.ParamsJSON = proto.String(`{"id":"unrelated"}`)
	if helpIndexSelected(tap) {
		t.Fatal("unrelated button selected help")
	}
}

func TestHelpSelectionCompatibility(t *testing.T) {
	for _, msg := range []*waE2E.Message{
		{ButtonsResponseMessage: &waE2E.ButtonsResponseMessage{SelectedButtonID: proto.String(helpIndexButtonID)}},
		{TemplateButtonReplyMessage: &waE2E.TemplateButtonReplyMessage{SelectedID: proto.String(helpIndexButtonID)}},
		{InteractiveResponseMessage: &waE2E.InteractiveResponseMessage{Body: &waE2E.InteractiveResponseMessage_Body{Text: proto.String(helpIndexButtonLabel)}}},
		{Conversation: proto.String("View all commands")},
		{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("View all commands")}},
	} {
		incoming, ok := DecodeMessage(nil, &events.Message{Message: msg})
		if !ok || incoming.Text != command.CurrentPrefix()+"help index" {
			t.Fatalf("did not route %T to help index", msg)
		}
	}
	if matchesHelpButton("unrelated", helpIndexButtonLabel) {
		t.Fatal("display text overrode unrelated ID")
	}
}

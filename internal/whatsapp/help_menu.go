package whatsapp

import (
	"encoding/json"
	"strings"

	"github.com/polymorfa/hypermeow"
	"github.com/polymorfa/hypermeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
)

const helpIndexButtonID = "sonicos.help.index"
const helpIndexButtonLabel = "View all commands"

func buildHelpMenu(body string, image *waE2E.ImageMessage) (*waE2E.Message, error) {
	msg, err := whatsmeow.BuildBusinessNativeFlowButtonsMessage(whatsmeow.BusinessNativeFlowButtonsMessageParams{
		Body: body, Footer: "SONICOS", ContextInfo: image.ContextInfo,
		Buttons: []whatsmeow.BusinessNativeFlowButton{{Name: "quick_reply", ParamsJSON: `{"display_text":"` + helpIndexButtonLabel + `","id":"` + helpIndexButtonID + `"}`}},
	})
	if err != nil {
		return nil, err
	}
	image.ContextInfo = nil
	msg.InteractiveMessage.Header = &waE2E.InteractiveMessage_Header{
		HasMediaAttachment: proto.Bool(true),
		Media:              &waE2E.InteractiveMessage_Header_ImageMessage{ImageMessage: image},
	}
	return msg, nil
}

func helpIndexSelected(msg *waE2E.Message) bool {
	if button := msg.GetButtonsResponseMessage(); button != nil {
		return matchesHelpButton(button.GetSelectedButtonID(), button.GetSelectedDisplayText())
	}
	if button := msg.GetTemplateButtonReplyMessage(); button != nil {
		return matchesHelpButton(button.GetSelectedID(), button.GetSelectedDisplayText())
	}
	interactive := msg.GetInteractiveResponseMessage()
	response := interactive.GetNativeFlowResponseMessage()
	if response == nil {
		return interactive != nil && matchesHelpButton("", interactive.GetBody().GetText())
	}
	if name := response.GetName(); name != "" && name != "quick_reply" {
		return false
	}
	var selection struct {
		ID          string `json:"id"`
		DisplayText string `json:"display_text"`
	}
	if params := response.GetParamsJSON(); params != "" && json.Unmarshal([]byte(params), &selection) != nil {
		return false
	}
	if selection.DisplayText == "" {
		selection.DisplayText = interactive.GetBody().GetText()
	}
	return matchesHelpButton(selection.ID, selection.DisplayText)
}

func matchesHelpButton(id, label string) bool {
	if id != "" {
		return id == helpIndexButtonID
	}
	return strings.EqualFold(strings.TrimSpace(label), helpIndexButtonLabel)
}

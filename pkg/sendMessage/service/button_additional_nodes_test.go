package send_service

import (
	"testing"

	waBinary "go.mau.fi/whatsmeow/binary"
)

func TestReplyButtonsUseButtonsBizNode(t *testing.T) {
	nodes := buttonAdditionalNodes("5511999999999@s.whatsapp.net", true, false, false)
	if len(nodes) != 2 || nodes[0].Tag != "biz" || nodes[1].Tag != "bot" {
		t.Fatalf("reply button nodes = %#v, want biz and bot", nodes)
	}
	children, ok := nodes[0].Content.([]waBinary.Node)
	if !ok || len(children) != 1 || children[0].Tag != "buttons" {
		t.Fatalf("reply button biz child = %#v, want buttons", nodes[0].Content)
	}

	groupNodes := buttonAdditionalNodes("120363000000000000@g.us", true, false, false)
	if len(groupNodes) != 1 || groupNodes[0].Tag != "biz" {
		t.Fatalf("group reply button nodes = %#v, want only biz", groupNodes)
	}
}

func TestButtonAdditionalNodesKeepNativeFlowForCTAAndPix(t *testing.T) {
	tests := []struct {
		name           string
		hasReply       bool
		hasOtherTypes  bool
		hasPix         bool
		wantNativeFlow string
	}{
		{name: "CTA", hasOtherTypes: true, wantNativeFlow: "mixed"},
		{name: "Pix", hasPix: true, wantNativeFlow: "payment_info"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			nodes := buttonAdditionalNodes("5511999999999@s.whatsapp.net", test.hasReply, test.hasOtherTypes, test.hasPix)
			if len(nodes) != 2 || nodes[0].Tag != "biz" || nodes[1].Tag != "bot" {
				t.Fatalf("native-flow button nodes = %#v, want biz and bot", nodes)
			}
			children, ok := nodes[0].Content.([]waBinary.Node)
			if !ok || len(children) != 1 {
				t.Fatalf("biz content = %#v, want one child", nodes[0].Content)
			}
			interactive := children[0]
			if interactive.Tag != "interactive" || interactive.Attrs["type"] != "native_flow" || interactive.Attrs["v"] != "1" {
				t.Fatalf("native-flow node = %#v, want interactive native_flow v1", interactive)
			}
			flowChildren, ok := interactive.Content.([]waBinary.Node)
			if !ok || len(flowChildren) != 1 {
				t.Fatalf("native-flow content = %#v, want one child", interactive.Content)
			}
			flow := flowChildren[0]
			if flow.Tag != "native_flow" || flow.Attrs["name"] != test.wantNativeFlow {
				t.Fatalf("native-flow payload = %#v, want %q", flow, test.wantNativeFlow)
			}
		})
	}
}

package sim

import (
	"encoding/binary"
	"testing"
)

func TestVirtualNetDHCPARPICMPAndUDP(t *testing.T) {
	vn := NewVirtualNet()
	if got := string(vn.HandleNet(NetOpName, NetPortSTA, nil)); got != "lioslab-wpa" {
		t.Fatalf("expected default SSID lioslab-wpa, got %q", got)
	}
	vn.UpdateSettings(WifiSettings{SSID: "lab-net", Password: "secret", BridgeHostNet: false})
	if got := string(vn.HandleNet(NetOpName, NetPortSTA, nil)); got != "lab-net" {
		t.Fatalf("expected updated SSID lab-net, got %q", got)
	}

	// Simulate STA link up
	linkPayload := append([]byte{0xAA, 0xBB, 0xCC, 0xDD, 0xEE, 0x01}, []byte("lab-net")...)
	vn.HandleNet(NetOpLink, NetPortSTA, linkPayload)
	if !vn.Status().Station {
		t.Fatalf("expected Station=true after NetOpLink")
	}

	// Build a minimal DHCP REQUEST frame (Ethernet + IPv4 + UDP 68->67 + BOOTP)
	bootp := make([]byte, 246)
	bootp[0] = 1 // BOOTREQUEST
	bootp[4], bootp[5], bootp[6], bootp[7] = 0x12, 0x34, 0x56, 0x78
	copy(bootp[28:34], []byte{0xAA, 0xBB, 0xCC, 0xDD, 0xEE, 0x01})
	bootp[236], bootp[237], bootp[238], bootp[239] = 99, 130, 83, 99
	bootp[240], bootp[241], bootp[242] = 53, 1, 3 // DHCPREQUEST
	bootp[243] = 255

	udp := make([]byte, 8+len(bootp))
	binary.BigEndian.PutUint16(udp[0:2], 68)
	binary.BigEndian.PutUint16(udp[2:4], 67)
	binary.BigEndian.PutUint16(udp[4:6], uint16(len(udp)))
	copy(udp[8:], bootp)

	ip := make([]byte, 20+len(udp))
	ip[0] = 0x45
	binary.BigEndian.PutUint16(ip[2:4], uint16(len(ip)))
	ip[8] = 64
	ip[9] = 17
	copy(ip[16:20], []byte{255, 255, 255, 255})
	copy(ip[20:], udp)

	eth := make([]byte, 14+len(ip))
	copy(eth[0:6], []byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF})
	copy(eth[6:12], []byte{0xAA, 0xBB, 0xCC, 0xDD, 0xEE, 0x01})
	binary.BigEndian.PutUint16(eth[12:14], 0x0800)
	copy(eth[14:], ip)

	vn.HandleNet(NetOpSend, NetPortSTA, eth)
	if st := vn.Status(); st.Address != "192.168.77.50" {
		t.Fatalf("expected DHCP lease 192.168.77.50, got %q", st.Address)
	}
	ackFrame := vn.HandleNet(NetOpRecv, NetPortSTA, nil)
	if len(ackFrame) < 42 {
		t.Fatalf("expected DHCPACK Ethernet frame, got %d bytes", len(ackFrame))
	}

	// Inject manual UDP datagram into board
	if err := vn.SendUDP(5005, []byte("ping")); err != nil {
		t.Fatalf("SendUDP failed: %v", err)
	}
	udpFrame := vn.HandleNet(NetOpRecv, NetPortSTA, nil)
	if len(udpFrame) < 42 {
		t.Fatalf("expected injected UDP frame, got %d bytes", len(udpFrame))
	}
}

func TestVirtualBTHCIAdvertisingAndGATT(t *testing.T) {
	bt := NewVirtualBT()

	// 1. HCI Reset (0x0C03)
	bt.HandleBT(BtOpSend, []byte{0x01, 0x03, 0x0C, 0x00})
	ev := bt.HandleBT(BtOpRecv, nil)
	if len(ev) < 7 || ev[0] != 0x04 || ev[1] != 0x0E || ev[6] != 0x00 {
		t.Fatalf("expected HCI Command Complete Success for Reset, got %x", ev)
	}

	// 2. LE Set Advertising Data with Complete Local Name "ESP32-Sim"
	name := "ESP32-Sim"
	adv := []byte{0x01, 0x08, 0x20, byte(len(name) + 3), byte(len(name) + 2), byte(len(name) + 1), 0x09}
	adv = append(adv, []byte(name)...)
	bt.HandleBT(BtOpSend, adv)
	_ = bt.HandleBT(BtOpRecv, nil)

	// 3. LE Set Advertising Enable (1)
	bt.HandleBT(BtOpSend, []byte{0x01, 0x0A, 0x20, 0x01, 0x01})
	_ = bt.HandleBT(BtOpRecv, nil)

	st := bt.Status()
	if !st.On || !st.Advertising || st.AdvName != "ESP32-Sim" {
		t.Fatalf("unexpected BLE status: %+v", st)
	}

	// 4. Virtual Phone Connect -> queues LE Connection Complete + ATT Primary Service Discovery
	bt.ConnectPhone()
	connEv := bt.HandleBT(BtOpRecv, nil)
	if len(connEv) < 4 || connEv[0] != 0x04 || connEv[1] != 0x3E {
		t.Fatalf("expected LE Meta Event on ConnectPhone, got %x", connEv)
	}
	attDisc := bt.HandleBT(BtOpRecv, nil)
	if len(attDisc) < 10 || attDisc[0] != 0x02 || attDisc[9] != 0x10 {
		t.Fatalf("expected ATT Read By Group Type Request, got %x", attDisc)
	}

	// 5. Board replies with a Primary Service (0x0001..0x0005, UUID 0xFFE0) + Notification
	svcResp := []byte{
		0x02, 0x40, 0x20, 0x0C, 0x00, 0x08, 0x00, 0x04, 0x00,
		0x11, 0x06, 0x01, 0x00, 0x05, 0x00, 0xE0, 0xFF,
	}
	bt.HandleBT(BtOpSend, svcResp)
	if len(bt.Status().Services) != 1 || bt.Status().Services[0].UUID != "0xFFE0" {
		t.Fatalf("expected discovered service 0xFFE0, got %+v", bt.Status().Services)
	}

	bt.DisconnectPhone()
	if bt.Status().PhoneState != "off" {
		t.Fatalf("expected PhoneState=off after disconnect")
	}
}

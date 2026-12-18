package sim

import (
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"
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

func TestWPA2FourWayHandshake(t *testing.T) {
	apMAC := [6]byte{0x02, 0x4c, 0x49, 0x4f, 0x00, 0x11}
	staMAC := [6]byte{0xAA, 0xBB, 0xCC, 0xDD, 0xEE, 0x01}
	ssid := []byte("lioslab-wpa")

	auth := newWPAAuthenticator("lioslab123", ssid, apMAC, staMAC)
	supp := newWPASupplicant("lioslab123", ssid, apMAC, staMAC)

	m1 := auth.BuildMessage1()
	m2, doneSupp := supp.Receive(m1)
	if len(m2) == 0 || doneSupp {
		t.Fatalf("expected M2 from supplicant, got len=%d done=%v", len(m2), doneSupp)
	}
	m3, doneAuth, wrongPass := auth.Receive(m2)
	if wrongPass || doneAuth || len(m3) == 0 {
		t.Fatalf("expected M3 from authenticator, got len=%d done=%v wrong=%v", len(m3), doneAuth, wrongPass)
	}
	m4, doneSupp := supp.Receive(m3)
	if len(m4) == 0 || !doneSupp {
		t.Fatalf("expected M4 + done from supplicant, got len=%d done=%v", len(m4), doneSupp)
	}
	_, doneAuth, wrongPass = auth.Receive(m4)
	if wrongPass || !doneAuth {
		t.Fatalf("expected authenticator done=true, got done=%v wrong=%v", doneAuth, wrongPass)
	}

	// Wrong password must fail MIC check cleanly
	badAuth := newWPAAuthenticator("correct-pass", ssid, apMAC, staMAC)
	badSupp := newWPASupplicant("wrong-pass!!", ssid, apMAC, staMAC)
	bm1 := badAuth.BuildMessage1()
	bm2, _ := badSupp.Receive(bm1)
	_, _, wrong := badAuth.Receive(bm2)
	if !wrong {
		t.Fatalf("expected wrongPass=true when passwords mismatch")
	}
}

func TestVirtualNetLANPortForwarderEndToEnd(t *testing.T) {
	vn := NewVirtualNet()
	defer vn.Close()

	// Bring board online with MAC & IP 192.168.77.50
	boardMAC := [6]byte{0xAA, 0xBB, 0xCC, 0xDD, 0xEE, 0x02}
	vn.HandleNet(NetOpLink, NetPortSTA, boardMAC[:])
	vn.mu.Lock()
	vn.guestIP = virtualLeaseIP
	vn.hasIP = true
	vn.mu.Unlock()

	hostPort, err := vn.AddPortForward(0, 8081, false)
	if err != nil {
		t.Fatalf("AddPortForward failed: %v", err)
	}
	if len(vn.Status().Forwards) != 1 || vn.Status().Forwards[0].BoardPort != 8081 {
		t.Fatalf("expected 1 forward rule targeting board :8081, got %+v", vn.Status().Forwards)
	}

	// Real TCP client connects to hostPort and sends an HTTP request
	clientDone := make(chan string, 1)
	go func() {
		conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", hostPort), 2*time.Second)
		if err != nil {
			clientDone <- "DIAL_ERR:" + err.Error()
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
		_, _ = conn.Write([]byte("GET /status HTTP/1.1\r\nHost: board\r\n\r\n"))
		raw, _ := io.ReadAll(conn)
		clientDone <- string(raw)
	}()

	// Helper to synthesize Ethernet+IPv4+TCP frame from simulated board -> VirtualNet
	sendFromBoard := func(dstPort uint16, seq, ack uint32, flags byte, payload []byte) {
		tcp := make([]byte, 20+len(payload))
		binary.BigEndian.PutUint16(tcp[0:2], 8081)
		binary.BigEndian.PutUint16(tcp[2:4], dstPort)
		binary.BigEndian.PutUint32(tcp[4:8], seq)
		binary.BigEndian.PutUint32(tcp[8:12], ack)
		tcp[12] = 0x50
		tcp[13] = flags
		binary.BigEndian.PutUint16(tcp[14:16], 8192)
		copy(tcp[20:], payload)

		ip := make([]byte, 20+len(tcp))
		ip[0] = 0x45
		binary.BigEndian.PutUint16(ip[2:4], uint16(len(ip)))
		ip[8] = 64
		ip[9] = 6
		copy(ip[12:16], virtualLeaseIP[:])
		copy(ip[16:20], virtualGatewayIP[:])
		copy(ip[20:], tcp)

		eth := make([]byte, 14+len(ip))
		copy(eth[0:6], virtualGatewayMAC[:])
		copy(eth[6:12], boardMAC[:])
		binary.BigEndian.PutUint16(eth[12:14], 0x0800)
		copy(eth[14:], ip)
		vn.HandleNet(NetOpSend, NetPortSTA, eth)
	}

	// Poll frames emitted by VirtualNet and respond like an ESP32 web server on :8081
	deadline := time.Now().Add(2 * time.Second)
	var boardSeq uint32 = 5000
	var gotReq bool
	for time.Now().Before(deadline) {
		frame := vn.HandleNet(NetOpRecv, NetPortSTA, nil)
		if len(frame) < 54 {
			time.Sleep(5 * time.Millisecond)
			continue
		}
		tcp := frame[34:]
		srcPort := binary.BigEndian.Uint16(tcp[0:2])
		seq := binary.BigEndian.Uint32(tcp[4:8])
		flags := tcp[13]
		dataOff := int(tcp[12]>>4) * 4
		payload := tcp[dataOff:]
		if flags&0x02 != 0 { // SYN -> send SYN+ACK
			sendFromBoard(srcPort, boardSeq, seq+1, 0x12, nil)
			boardSeq++
		} else if len(payload) > 0 && strings.HasPrefix(string(payload), "GET /status") {
			gotReq = true
			resp := []byte("HTTP/1.1 200 OK\r\nContent-Length: 13\r\n\r\nOK-FROM-ESP32")
			sendFromBoard(srcPort, boardSeq, seq+uint32(len(payload)), 0x18, resp)
			boardSeq += uint32(len(resp))
			sendFromBoard(srcPort, boardSeq, seq+uint32(len(payload)), 0x11, nil) // FIN+ACK
			break
		}
	}
	if !gotReq {
		t.Fatalf("board never received forwarded GET /status request")
	}
	resp := <-clientDone
	if !strings.Contains(resp, "OK-FROM-ESP32") {
		t.Fatalf("expected forwarded response containing OK-FROM-ESP32, got %q", resp)
	}

	vn.RemovePortForward(hostPort)
	if len(vn.Status().Forwards) != 0 {
		t.Fatalf("expected forward rule removed")
	}
}

func TestVirtualNetEspNowTXRXAndEchoPeer(t *testing.T) {
	vn := NewVirtualNet()
	defer vn.Close()
	vn.SetEspNowEcho(true)

	// Send an ESP-NOW broadcast frame from board without AP association
	boardMAC := [6]byte{0x24, 0x0a, 0xc4, 0x00, 0x01, 0x10}
	bcast := [6]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}
	action := BuildEspNowActionBody([]byte("sensor=42"))
	txEnv := make([]byte, 14+len(action))
	copy(txEnv[0:6], bcast[:])
	copy(txEnv[6:12], boardMAC[:])
	txEnv[12], txEnv[13] = 0x88, 0xFA
	copy(txEnv[14:], action)

	vn.HandleNet(NetOpSend, NetPortEspNow, txEnv)
	st := vn.Status()
	if st.EspNowTx != 1 || st.EspNowRx != 1 {
		t.Fatalf("expected EspNowTx=1 EspNowRx=1 after echo, got tx=%d rx=%d", st.EspNowTx, st.EspNowRx)
	}

	// Verify echo frame is queued on NetPortEspNow with matching payload
	rx := vn.HandleNet(NetOpRecv, NetPortEspNow, nil)
	if len(rx) <= 14 || rx[12] != 0x88 || rx[13] != 0xFA {
		t.Fatalf("expected ESP-NOW echo envelope on NetPortEspNow, got len=%d", len(rx))
	}
	if got := string(ParseEspNowPayload(rx[14:])); got != "sensor=42" {
		t.Fatalf("expected echoed payload %q, got %q", "sensor=42", got)
	}

	// Manual injection from virtual peer works even with Echo off and AP down
	vn.SetEspNowEcho(false)
	vn.SendEspNow(VirtualEspNowPeerMAC, boardMAC, []byte("cmd:led=1"))
	inj := vn.HandleNet(NetOpRecv, NetPortEspNow, nil)
	if got := string(ParseEspNowPayload(inj[14:])); got != "cmd:led=1" {
		t.Fatalf("expected injected payload %q, got %q", "cmd:led=1", got)
	}
}

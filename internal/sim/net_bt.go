package sim

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"time"
)

// WifiSettings mirrors Lioslab's Wi-Fi configuration (open "lioslab" + WPA2 AP + chip AP).
type WifiSettings struct {
	SSID          string
	Password      string
	APPassword    string
	BridgeHostNet bool // Bridge outbound TCP/UDP/DNS directly to host OS network (zero CORS!)
}

// DefaultWifiSettings returns Lioslab's standard virtual AP credentials with host bridging enabled.
func DefaultWifiSettings() WifiSettings {
	return WifiSettings{
		SSID:          "lioslab-wpa",
		Password:      "lioslab123",
		APPassword:    "12345678",
		BridgeHostNet: true,
	}
}

// PortForwardStatus describes one active Host -> Simulated Board TCP port forwarder rule.
type PortForwardStatus struct {
	HostPort    uint16
	BoardPort   uint16
	LANExpose   bool
	BindAddr    string
	ActiveConns int
}

// NetStatus snapshots the current virtual Wi-Fi / LAN state for the Simulator Wi-Fi popover.
type NetStatus struct {
	Station        bool
	AccessPoint    bool
	Address        string
	Gateway        string
	PeerMAC        string
	HostLANIP      string
	TxPackets      uint64
	RxPackets      uint64
	EspNowTx       uint64
	EspNowRx       uint64
	EspNowEcho     bool
	LastHTTPStatus string
	LastHTTPBody   string
	Forwards       []PortForwardStatus
	Log            []string
}

type netFrame struct {
	port uint32
	data []byte
}

type tcpFlowKey struct {
	guestPort uint16
	dstIP     [4]byte
	dstPort   uint16
}

type tcpFlow struct {
	key       tcpFlowKey
	port      uint32
	guestIP   [4]byte
	guestMAC  [6]byte
	hostSeq   uint32
	guestNext uint32
	conn      net.Conn
	writeCh   chan []byte
	inbound   bool
	synCh     chan error
	synDone   bool
	respBuf   bytes.Buffer
	onDone    func(string)
	closed    bool
}

func (f *tcpFlow) startWriter() {
	if f.conn == nil || f.writeCh != nil {
		return
	}
	f.writeCh = make(chan []byte, 64)
	go func(c net.Conn, ch chan []byte) {
		for chunk := range ch {
			_, _ = c.Write(chunk)
		}
		if tc, ok := c.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		} else {
			_ = c.Close()
		}
	}(f.conn, f.writeCh)
}

func (f *tcpFlow) enqueueWrite(b []byte) {
	if f.writeCh == nil || len(b) == 0 {
		return
	}
	cp := append([]byte(nil), b...)
	select {
	case f.writeCh <- cp:
	default:
	}
}

func (f *tcpFlow) closeWriter(abort bool) {
	if f.writeCh != nil {
		close(f.writeCh)
		f.writeCh = nil
	}
	if abort && f.conn != nil {
		_ = f.conn.Close()
	}
}

type portForwardEntry struct {
	hostPort    uint16
	boardPort   uint16
	lanExpose   bool
	bindAddr    string
	ln          net.Listener
	activeConns int
}

var (
	virtualGatewayMAC = [6]byte{0x02, 0x4c, 0x49, 0x4f, 0x00, 0x02}
	virtualGatewayIP  = [4]byte{192, 168, 77, 1}
	virtualLeaseIP    = [4]byte{192, 168, 77, 50}
)

// VirtualNet emulates the Ethernet/IPv4/DHCP/ARP/ICMP/DNS/UDP/TCP network behind Lioslab's air.rs radio,
// with WPA2 4-way handshake and multi-port LAN TCP port forwarding (Host -> Simulated Board).
type VirtualNet struct {
	mu         sync.Mutex
	settings   WifiSettings
	staUp      bool
	apUp       bool
	guestMAC   [6]byte
	guestIP    [4]byte
	hasIP      bool
	txCount    uint64
	rxCount    uint64
	espNowTx   uint64
	espNowRx   uint64
	espNowEcho bool
	rxQueue    []netFrame
	log        []string
	nextISN    uint32
	flows      map[tcpFlowKey]*tcpFlow
	dnsMap     map[[4]byte]string
	nextDNS    byte
	lastHTTP   string
	lastBody   string

	// WPA2 4-way handshake state (STA authenticator & AP supplicant)
	wpaAuth *WPAAuthenticator
	wpaSupp *WPASupplicant

	// Active Host -> Board LAN TCP port forwarders (preserved across firmware resets)
	forwards map[uint16]*portForwardEntry
}

// NewVirtualNet constructs a fresh virtual Wi-Fi gateway/router for a Simulator Bench.
func NewVirtualNet() *VirtualNet {
	return &VirtualNet{
		settings: DefaultWifiSettings(),
		nextISN:  0x10420000,
		flows:    make(map[tcpFlowKey]*tcpFlow),
		dnsMap:   make(map[[4]byte]string),
		nextDNS:  10,
		forwards: make(map[uint16]*portForwardEntry),
	}
}

// Settings returns the current Wi-Fi settings snapshot.
func (n *VirtualNet) Settings() WifiSettings {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.settings
}

// UpdateSettings updates Wi-Fi SSID/password/host-bridge configuration.
func (n *VirtualNet) UpdateSettings(s WifiSettings) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if strings.TrimSpace(s.SSID) == "" {
		s.SSID = "lioslab-wpa"
	}
	n.settings = s
	n.logfLocked("Wi-Fi config updated (SSID=%q, HostBridge=%v)", s.SSID, s.BridgeHostNet)
}

// Reset clears live link state, DHCP leases, WPA2 sessions, and open TCP flows while preserving Wi-Fi settings & port forward rules.
func (n *VirtualNet) Reset() {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, f := range n.flows {
		f.closed = true
		if f.synCh != nil && !f.synDone {
			f.synDone = true
			select {
			case f.synCh <- io.EOF:
			default:
			}
		}
		f.closeWriter(true)
	}
	n.flows = make(map[tcpFlowKey]*tcpFlow)
	n.rxQueue = nil
	n.staUp = false
	n.apUp = false
	n.hasIP = false
	n.guestIP = [4]byte{}
	n.guestMAC = [6]byte{}
	n.wpaAuth = nil
	n.wpaSupp = nil
	n.txCount = 0
	n.rxCount = 0
	n.espNowTx = 0
	n.espNowRx = 0
	n.lastHTTP = ""
	n.lastBody = ""
	n.log = nil
}

// Close shuts down all open TCP flows and LAN port forwarder listeners cleanly.
func (n *VirtualNet) Close() {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, f := range n.flows {
		f.closed = true
		f.closeWriter(true)
	}
	n.flows = make(map[tcpFlowKey]*tcpFlow)
	for hp, fw := range n.forwards {
		if fw.ln != nil {
			_ = fw.ln.Close()
		}
		delete(n.forwards, hp)
	}
}

// HostLANIP returns the host machine's primary non-loopback LAN IPv4 address (e.g. "192.168.1.15"),
// falling back to "127.0.0.1" if offline.
func HostLANIP() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return "127.0.0.1"
	}
	fallback := ""
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			v4 := ipNet.IP.To4()
			if v4 == nil || v4.IsLoopback() || v4.IsLinkLocalUnicast() {
				continue
			}
			// Prefer standard RFC1918 LAN ranges (192.168.x.x, 10.x.x.x, 172.16-31.x.x)
			if v4[0] == 192 && v4[1] == 168 {
				return v4.String()
			}
			if fallback == "" {
				fallback = v4.String()
			}
		}
	}
	if fallback != "" {
		return fallback
	}
	return "127.0.0.1"
}

// AddPortForward binds a real TCP listener on the host (0.0.0.0 if lanExpose else 127.0.0.1)
// and forwards every incoming connection bidirectionally to boardPort on the simulated MCU.
func (n *VirtualNet) AddPortForward(hostPort, boardPort uint16, lanExpose bool) (uint16, error) {
	if boardPort == 0 {
		return 0, fmt.Errorf("board port must be 1..65535")
	}
	bindHost := "127.0.0.1"
	if lanExpose {
		bindHost = "0.0.0.0"
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("%s:%d", bindHost, hostPort))
	if err != nil {
		return 0, fmt.Errorf("listen %s:%d: %w", bindHost, hostPort, err)
	}
	actualPort := uint16(ln.Addr().(*net.TCPAddr).Port)

	n.mu.Lock()
	if existing, ok := n.forwards[actualPort]; ok {
		if existing.ln != nil {
			_ = existing.ln.Close()
		}
	}
	entry := &portForwardEntry{
		hostPort:  actualPort,
		boardPort: boardPort,
		lanExpose: lanExpose,
		bindAddr:  bindHost,
		ln:        ln,
	}
	n.forwards[actualPort] = entry
	scope := "localhost"
	if lanExpose {
		scope = "LAN " + HostLANIP()
	}
	n.logfLocked("Forward active: %s:%d -> board :%d", scope, actualPort, boardPort)
	n.mu.Unlock()

	go n.acceptPortForwardLoop(entry)
	return actualPort, nil
}

// RemovePortForward stops and removes an active host->board TCP forwarder rule.
func (n *VirtualNet) RemovePortForward(hostPort uint16) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if fw, ok := n.forwards[hostPort]; ok {
		if fw.ln != nil {
			_ = fw.ln.Close()
		}
		delete(n.forwards, hostPort)
		n.logfLocked("Forward stopped: :%d -> board :%d", hostPort, fw.boardPort)
	}
}

func (n *VirtualNet) acceptPortForwardLoop(entry *portForwardEntry) {
	for {
		conn, err := entry.ln.Accept()
		if err != nil {
			return
		}
		go n.handleForwardedConn(entry, conn)
	}
}

func (n *VirtualNet) handleForwardedConn(entry *portForwardEntry, conn net.Conn) {
	defer conn.Close()

	n.mu.Lock()
	if !n.hasIP {
		n.logfLocked("Forward :%d rejected client (board has no IP yet)", entry.hostPort)
		n.mu.Unlock()
		return
	}
	entry.activeConns++
	netPort := NetPortSTA
	if !n.staUp && n.apUp {
		netPort = NetPortAP
	}
	n.nextISN += 64000
	srcPort := uint16(42000 + (n.nextISN/64000)%16000)
	key := tcpFlowKey{guestPort: entry.boardPort, dstIP: n.guestIP, dstPort: srcPort}
	f := &tcpFlow{
		key:      key,
		port:     netPort,
		guestIP:  n.guestIP,
		guestMAC: n.guestMAC,
		hostSeq:  n.nextISN,
		conn:     conn,
		inbound:  true,
		synCh:    make(chan error, 1),
	}
	f.startWriter()
	n.flows[key] = f
	// Send initial SYN to the simulated board
	n.sendTCPLocked(netPort, virtualGatewayIP, srcPort, n.guestIP, entry.boardPort, f.hostSeq, 0, 0x02, nil)
	f.hostSeq++
	n.logfLocked("LAN client %s -> board :%d", conn.RemoteAddr().String(), entry.boardPort)
	n.mu.Unlock()

	defer func() {
		n.mu.Lock()
		if entry.activeConns > 0 {
			entry.activeConns--
		}
		if !f.closed {
			f.closed = true
			n.sendTCPLocked(f.port, virtualGatewayIP, f.key.dstPort, f.guestIP, f.key.guestPort, f.hostSeq, f.guestNext, 0x11, nil)
			delete(n.flows, key)
		}
		n.mu.Unlock()
	}()

	// Wait for the simulated board's SYN+ACK (up to 4s)
	select {
	case err := <-f.synCh:
		if err != nil {
			return
		}
	case <-time.After(4 * time.Second):
		n.mu.Lock()
		if !f.closed {
			n.logfLocked("Forward :%d -> board :%d timed out waiting for SYN+ACK", entry.hostPort, entry.boardPort)
		}
		n.mu.Unlock()
		return
	}

	// Pump host -> board stream (supports HTTP, WebSocket, SSE, raw TCP)
	buf := make([]byte, 1200)
	for {
		got, err := conn.Read(buf)
		if got > 0 {
			chunk := append([]byte(nil), buf[:got]...)
			n.mu.Lock()
			if f.closed {
				n.mu.Unlock()
				return
			}
			n.sendTCPLocked(f.port, virtualGatewayIP, f.key.dstPort, f.guestIP, f.key.guestPort, f.hostSeq, f.guestNext, 0x18, chunk)
			f.hostSeq += uint32(len(chunk))
			n.mu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

// Status returns a UI-safe snapshot of virtual Wi-Fi link & traffic state.
func (n *VirtualNet) Status() NetStatus {
	n.mu.Lock()
	defer n.mu.Unlock()
	addr := ""
	if n.hasIP {
		addr = fmt.Sprintf("%d.%d.%d.%d", n.guestIP[0], n.guestIP[1], n.guestIP[2], n.guestIP[3])
	}
	macStr := ""
	if n.staUp || n.apUp {
		macStr = fmt.Sprintf("%02x:%02x:%02x:%02x:%02x:%02x",
			n.guestMAC[0], n.guestMAC[1], n.guestMAC[2], n.guestMAC[3], n.guestMAC[4], n.guestMAC[5])
	}
	logCopy := make([]string, len(n.log))
	copy(logCopy, n.log)
	fwds := make([]PortForwardStatus, 0, len(n.forwards))
	for _, fw := range n.forwards {
		fwds = append(fwds, PortForwardStatus{
			HostPort:    fw.hostPort,
			BoardPort:   fw.boardPort,
			LANExpose:   fw.lanExpose,
			BindAddr:    fw.bindAddr,
			ActiveConns: fw.activeConns,
		})
	}
	slices.SortFunc(fwds, func(a, b PortForwardStatus) int {
		if a.HostPort < b.HostPort {
			return -1
		}
		if a.HostPort > b.HostPort {
			return 1
		}
		return 0
	})
	return NetStatus{
		Station:        n.staUp,
		AccessPoint:    n.apUp,
		Address:        addr,
		Gateway:        "192.168.77.1",
		PeerMAC:        macStr,
		HostLANIP:      HostLANIP(),
		TxPackets:      n.txCount,
		RxPackets:      n.rxCount,
		EspNowTx:       n.espNowTx,
		EspNowRx:       n.espNowRx,
		EspNowEcho:     n.espNowEcho,
		LastHTTPStatus: n.lastHTTP,
		LastHTTPBody:   n.lastBody,
		Forwards:       fwds,
		Log:            logCopy,
	}
}

func (n *VirtualNet) logfLocked(format string, args ...any) {
	line := fmt.Sprintf("[%s] %s", time.Now().Format("15:04:05"), fmt.Sprintf(format, args...))
	n.log = append(n.log, line)
	if len(n.log) > 120 {
		n.log = append([]string(nil), n.log[len(n.log)-100:]...)
	}
}

func (n *VirtualNet) enqueueLocked(port uint32, frame []byte) {
	if len(n.rxQueue) >= 128 {
		n.rxQueue = n.rxQueue[1:]
	}
	cp := make([]byte, len(frame))
	copy(cp, frame)
	n.rxQueue = append(n.rxQueue, netFrame{port: port, data: cp})
	n.rxCount++
}

// HandleNet processes one Lioslab air.rs host_net callback (Send / Recv / Link / Name).
func (n *VirtualNet) HandleNet(op, port uint32, data []byte) []byte {
	n.mu.Lock()
	defer n.mu.Unlock()

	switch op {
	case NetOpName:
		return []byte(n.settings.SSID)

	case NetOpLink:
		if len(data) >= 6 {
			copy(n.guestMAC[:], data[:6])
		}
		ssidName := ""
		if len(data) > 6 {
			ssidName = string(data[6:])
		}
		if port == NetPortSTA {
			n.staUp = true
			if ssidName != "" {
				n.logfLocked("STA associated WPA2 %q (MAC %02x:%02x:%02x:%02x:%02x:%02x) — starting 4-way handshake",
					ssidName, n.guestMAC[0], n.guestMAC[1], n.guestMAC[2], n.guestMAC[3], n.guestMAC[4], n.guestMAC[5])
				auth := newWPAAuthenticator(n.settings.Password, []byte(ssidName), wpaBSSID, n.guestMAC)
				n.wpaAuth = auth
				// Send M1 after brief readiness delay (matching Lioslab's 30ms authenticator wait)
				staMAC := n.guestMAC
				go func() {
					time.Sleep(35 * time.Millisecond)
					n.mu.Lock()
					defer n.mu.Unlock()
					if n.wpaAuth == auth && auth.stage == 0 {
						n.sendEAPOLLocked(NetPortSTA, staMAC, wpaBSSID, auth.BuildMessage1())
					}
				}()
			} else {
				n.wpaAuth = nil
				n.logfLocked("STA associated with virtual AP \"lioslab\"")
			}
		} else if port == NetPortAP {
			n.apUp = true
			if ssidName != "" {
				n.wpaSupp = newWPASupplicant(n.settings.APPassword, []byte(ssidName), n.guestMAC, wpaClientMAC)
				n.logfLocked("Virtual client joining board WPA2 AP %q", ssidName)
			} else {
				n.wpaSupp = nil
				n.logfLocked("Virtual client joined board open AP")
			}
		}
		return nil

	case NetOpRecv:
		for i, f := range n.rxQueue {
			if f.port == port {
				n.rxQueue = append(n.rxQueue[:i], n.rxQueue[i+1:]...)
				return f.data
			}
		}
		return nil

	case NetOpSend:
		if len(data) < 14 {
			return nil
		}
		n.txCount++
		copy(n.guestMAC[:], data[6:12])
		etherType := binary.BigEndian.Uint16(data[12:14])
		payload := data[14:]
		switch etherType {
		case 0x0806: // ARP
			n.handleARPLocked(port, payload)
		case 0x0800: // IPv4
			n.handleIPv4Locked(port, payload)
		case 0x888E: // EAPOL (WPA2 4-way handshake)
			n.handleEAPOLLocked(port, payload)
		case 0x88FA: // ESP-NOW connectionless 802.11 Vendor-Specific Action frame
			if port == NetPortEspNow {
				n.handleEspNowTXLocked(data)
			}
		}
		return nil
	}
	return nil
}

// VirtualEspNowPeerMAC is the virtual peer MAC used when injecting or echoing ESP-NOW frames from the IDE.
var VirtualEspNowPeerMAC = [6]byte{0x02, 0x4c, 0x49, 0x4f, 0x00, 0xe0}

// BuildEspNowActionBody wraps a user payload (<=250 bytes) into an IEEE 802.11 Espressif ESP-NOW v1 Action body.
func BuildEspNowActionBody(payload []byte) []byte {
	if len(payload) > 250 {
		payload = payload[:250]
	}
	out := make([]byte, 15+len(payload))
	out[0] = 0x7F // Category: Vendor-Specific Action
	out[1], out[2], out[3] = 0x18, 0xFE, 0x34
	out[4], out[5], out[6], out[7] = 0x12, 0x34, 0x56, 0x78
	out[8] = 0xDD // Vendor-Specific Content IE
	out[9] = byte(5 + len(payload))
	out[10], out[11], out[12] = 0x18, 0xFE, 0x34
	out[13] = 0x04 // Type: ESP-NOW
	out[14] = 0x01 // Version: 1
	copy(out[15:], payload)
	return out
}

// ParseEspNowPayload extracts the user payload bytes from an IEEE 802.11 ESP-NOW Action frame body.
func ParseEspNowPayload(actionBody []byte) []byte {
	if len(actionBody) >= 15 && actionBody[0] == 0x7F && actionBody[8] == 0xDD {
		ieLen := int(actionBody[9])
		if ieLen >= 5 && 10+ieLen <= len(actionBody) {
			return actionBody[15 : 10+ieLen]
		}
	}
	return actionBody
}

// SetEspNowEcho enables or disables automatic virtual peer echo on outbound ESP-NOW frames.
func (n *VirtualNet) SetEspNowEcho(enabled bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.espNowEcho = enabled
	n.logfLocked("ESP-NOW virtual echo peer %s", map[bool]string{true: "enabled", false: "disabled"}[enabled])
}

// SendEspNow injects a connectionless ESP-NOW packet directly into the simulated board's Wi-Fi MAC RX queue.
func (n *VirtualNet) SendEspNow(fromMAC, toMAC [6]byte, payload []byte) {
	n.mu.Lock()
	defer n.mu.Unlock()
	action := BuildEspNowActionBody(payload)
	if toMAC == ([6]byte{}) {
		if n.guestMAC != ([6]byte{}) {
			toMAC = n.guestMAC
		} else {
			toMAC = [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
		}
	}
	env := make([]byte, 14+len(action))
	copy(env[0:6], toMAC[:])
	copy(env[6:12], fromMAC[:])
	env[12], env[13] = 0x88, 0xFA
	copy(env[14:], action)
	n.enqueueLocked(NetPortEspNow, env)
	n.espNowRx++
	n.logfLocked("ESP-NOW RX <- %02x:%02x:%02x:%02x:%02x:%02x (%dB): %s",
		fromMAC[0], fromMAC[1], fromMAC[2], fromMAC[3], fromMAC[4], fromMAC[5], len(payload), previewPrintable(payload, 32))
}

func (n *VirtualNet) handleEspNowTXLocked(frame []byte) {
	var dst, src [6]byte
	copy(dst[:], frame[0:6])
	copy(src[:], frame[6:12])
	action := frame[14:]
	payload := ParseEspNowPayload(action)
	n.espNowTx++
	n.logfLocked("ESP-NOW TX -> %02x:%02x:%02x:%02x:%02x:%02x (%dB): %s",
		dst[0], dst[1], dst[2], dst[3], dst[4], dst[5], len(payload), previewPrintable(payload, 32))
	if n.espNowEcho {
		replyAction := BuildEspNowActionBody(payload)
		env := make([]byte, 14+len(replyAction))
		copy(env[0:6], src[:])
		copy(env[6:12], VirtualEspNowPeerMAC[:])
		env[12], env[13] = 0x88, 0xFA
		copy(env[14:], replyAction)
		n.enqueueLocked(NetPortEspNow, env)
		n.espNowRx++
	}
}

func previewPrintable(b []byte, limit int) string {
	if len(b) > limit {
		b = b[:limit]
	}
	var sb strings.Builder
	for _, c := range b {
		if c >= 32 && c < 127 {
			sb.WriteByte(c)
		} else {
			sb.WriteByte('.')
		}
	}
	return sb.String()
}

func (n *VirtualNet) sendEAPOLLocked(port uint32, dstMAC, srcMAC [6]byte, eapol []byte) {
	frame := make([]byte, 14+len(eapol))
	copy(frame[0:6], dstMAC[:])
	copy(frame[6:12], srcMAC[:])
	binary.BigEndian.PutUint16(frame[12:14], 0x888E)
	copy(frame[14:], eapol)
	n.enqueueLocked(port, frame)
}

func (n *VirtualNet) handleEAPOLLocked(port uint32, eapol []byte) {
	if port == NetPortSTA && n.wpaAuth != nil {
		reply, done, wrongPass := n.wpaAuth.Receive(eapol)
		if wrongPass {
			n.logfLocked("WPA2 handshake failed: wrong password (check Wi-Fi settings)")
			return
		}
		if len(reply) > 0 {
			n.sendEAPOLLocked(NetPortSTA, n.guestMAC, wpaBSSID, reply)
		}
		if done {
			n.logfLocked("WPA2 4-way handshake complete (STA authenticated)")
		}
		return
	}
	if port == NetPortAP && n.wpaSupp != nil {
		reply, done := n.wpaSupp.Receive(eapol)
		if len(reply) > 0 {
			n.sendEAPOLLocked(NetPortAP, n.guestMAC, wpaClientMAC, reply)
		}
		if done {
			n.logfLocked("WPA2 4-way handshake complete (client joined board AP)")
		}
		return
	}
	n.logfLocked("EAPOL frame (%d B) on port %d", len(eapol), port)
}

func (n *VirtualNet) handleARPLocked(port uint32, pkt []byte) {
	if len(pkt) < 28 {
		return
	}
	oper := binary.BigEndian.Uint16(pkt[6:8])
	if oper != 1 { // only ARP Request
		return
	}
	var senderMAC [6]byte
	var senderIP, targetIP [4]byte
	copy(senderMAC[:], pkt[8:14])
	copy(senderIP[:], pkt[14:18])
	copy(targetIP[:], pkt[24:28])
	if senderIP != ([4]byte{}) {
		n.guestIP = senderIP
		n.hasIP = true
	}
	// Answer ARP for gateway or any routed IP in our virtual subnet
	var reply [42]byte
	copy(reply[0:6], senderMAC[:])
	copy(reply[6:12], virtualGatewayMAC[:])
	binary.BigEndian.PutUint16(reply[12:14], 0x0806)
	binary.BigEndian.PutUint16(reply[14:16], 1)      // Ethernet
	binary.BigEndian.PutUint16(reply[16:18], 0x0800) // IPv4
	reply[18] = 6
	reply[19] = 4
	binary.BigEndian.PutUint16(reply[20:22], 2) // Reply
	copy(reply[22:28], virtualGatewayMAC[:])
	copy(reply[28:32], targetIP[:])
	copy(reply[32:38], senderMAC[:])
	copy(reply[38:42], senderIP[:])
	n.enqueueLocked(port, reply[:])
}

func (n *VirtualNet) handleIPv4Locked(port uint32, ip []byte) {
	if len(ip) < 20 || (ip[0]>>4) != 4 {
		return
	}
	ihl := int(ip[0]&0x0F) * 4
	totalLen := int(binary.BigEndian.Uint16(ip[2:4]))
	if ihl < 20 || totalLen > len(ip) || totalLen < ihl {
		return
	}
	proto := ip[9]
	var srcIP, dstIP [4]byte
	copy(srcIP[:], ip[12:16])
	copy(dstIP[:], ip[16:20])
	if srcIP != ([4]byte{}) && srcIP != ([4]byte{255, 255, 255, 255}) {
		n.guestIP = srcIP
		n.hasIP = true
	}
	body := ip[ihl:totalLen]
	switch proto {
	case 1: // ICMP
		n.handleICMPLocked(port, srcIP, dstIP, body)
	case 17: // UDP
		n.handleUDPLocked(port, srcIP, dstIP, body)
	case 6: // TCP
		n.handleTCPLocked(port, srcIP, dstIP, body)
	}
}

func (n *VirtualNet) handleICMPLocked(port uint32, srcIP, dstIP [4]byte, icmp []byte) {
	if len(icmp) < 8 || icmp[0] != 8 { // Echo Request
		return
	}
	reply := make([]byte, len(icmp))
	copy(reply, icmp)
	reply[0] = 0 // Echo Reply
	reply[2] = 0
	reply[3] = 0
	binary.BigEndian.PutUint16(reply[2:4], inetChecksum(reply))
	n.sendIPv4Locked(port, dstIP, srcIP, 1, reply)
	n.logfLocked("ICMP ping %d.%d.%d.%d -> reply", dstIP[0], dstIP[1], dstIP[2], dstIP[3])
}

func (n *VirtualNet) handleUDPLocked(port uint32, srcIP, dstIP [4]byte, udp []byte) {
	if len(udp) < 8 {
		return
	}
	srcPort := binary.BigEndian.Uint16(udp[0:2])
	dstPort := binary.BigEndian.Uint16(udp[2:4])
	udpLen := int(binary.BigEndian.Uint16(udp[4:6]))
	if udpLen < 8 || udpLen > len(udp) {
		return
	}
	payload := udp[8:udpLen]

	// 1. DHCP Server (UDP 68 -> 67)
	if dstPort == 67 && len(payload) >= 240 {
		n.handleDHCPLocked(port, payload)
		return
	}
	// 2. DNS Resolver (UDP :53)
	if dstPort == 53 && len(payload) >= 12 {
		n.handleDNSLocked(port, srcIP, srcPort, dstIP, payload)
		return
	}
	// 3. Real Host UDP Bridge (when enabled)
	if n.settings.BridgeHostNet && dstIP != virtualGatewayIP {
		host := n.resolveHostLocked(dstIP)
		go n.bridgeOutboundUDP(port, srcIP, srcPort, dstIP, dstPort, host, append([]byte(nil), payload...))
		return
	}
	n.logfLocked("UDP :%d -> %d.%d.%d.%d:%d (%d B)", srcPort, dstIP[0], dstIP[1], dstIP[2], dstIP[3], dstPort, len(payload))
}

func (n *VirtualNet) handleDHCPLocked(port uint32, bootp []byte) {
	if bootp[0] != 1 { // BOOTREQUEST
		return
	}
	xid := bootp[4:8]
	chaddr := bootp[28:34]
	msgType := byte(0)
	for i := 240; i < len(bootp); {
		opt := bootp[i]
		if opt == 255 {
			break
		}
		if opt == 0 {
			i++
			continue
		}
		if i+1 >= len(bootp) {
			break
		}
		ol := int(bootp[i+1])
		if i+2+ol > len(bootp) {
			break
		}
		if opt == 53 && ol >= 1 {
			msgType = bootp[i+2]
		}
		i += 2 + ol
	}
	var replyType byte
	switch msgType {
	case 1: // DISCOVER -> OFFER
		replyType = 2
	case 3: // REQUEST -> ACK
		replyType = 5
		n.guestIP = virtualLeaseIP
		n.hasIP = true
		n.logfLocked("DHCP lease assigned: 192.168.77.50 (gw 192.168.77.1)")
	default:
		return
	}

	resp := make([]byte, 300)
	resp[0] = 2 // BOOTREPLY
	resp[1] = 1 // Ethernet
	resp[2] = 6
	copy(resp[4:8], xid)
	copy(resp[16:20], virtualLeaseIP[:])   // yiaddr
	copy(resp[20:24], virtualGatewayIP[:]) // siaddr
	copy(resp[28:34], chaddr)
	// Magic cookie 99.130.83.99
	resp[236], resp[237], resp[238], resp[239] = 99, 130, 83, 99
	o := 240
	putOpt := func(code byte, val ...byte) {
		resp[o] = code
		resp[o+1] = byte(len(val))
		copy(resp[o+2:], val)
		o += 2 + len(val)
	}
	putOpt(53, replyType)
	putOpt(54, virtualGatewayIP[0], virtualGatewayIP[1], virtualGatewayIP[2], virtualGatewayIP[3])
	putOpt(51, 0, 0, 0x0E, 0x10) // 3600s lease
	putOpt(1, 255, 255, 255, 0)
	putOpt(3, virtualGatewayIP[0], virtualGatewayIP[1], virtualGatewayIP[2], virtualGatewayIP[3])
	putOpt(6, virtualGatewayIP[0], virtualGatewayIP[1], virtualGatewayIP[2], virtualGatewayIP[3])
	resp[o] = 255
	o++

	dst := [4]byte{255, 255, 255, 255}
	n.sendUDPLocked(port, virtualGatewayIP, 67, dst, 68, resp[:o])
}

func (n *VirtualNet) handleDNSLocked(port uint32, srcIP [4]byte, srcPort uint16, dstIP [4]byte, req []byte) {
	// Parse single DNS question name
	pos := 12
	var parts []string
	for pos < len(req) && req[pos] != 0 {
		l := int(req[pos])
		pos++
		if pos+l > len(req) {
			return
		}
		parts = append(parts, string(req[pos:pos+l]))
		pos += l
	}
	if pos+5 > len(req) {
		return
	}
	qEnd := pos + 5
	hostname := strings.Join(parts, ".")
	bridge := n.settings.BridgeHostNet
	reqCopy := append([]byte(nil), req[:qEnd]...)

	// Resolve asynchronously so we never block the 60 Hz simulation loop!
	go func() {
		var resolved [4]byte
		ok := false
		if bridge && hostname != "" {
			if ips, err := net.LookupIP(hostname); err == nil {
				for _, ip := range ips {
					if v4 := ip.To4(); v4 != nil {
						copy(resolved[:], v4)
						ok = true
						break
					}
				}
			}
		}
		n.mu.Lock()
		defer n.mu.Unlock()
		if !ok {
			// Assign deterministic synthetic IP in 198.18.0.x so offline firmware still progresses
			resolved = [4]byte{198, 18, 0, n.nextDNS}
			n.nextDNS++
			if n.nextDNS > 250 {
				n.nextDNS = 10
			}
		}
		n.dnsMap[resolved] = hostname
		n.logfLocked("DNS %s -> %d.%d.%d.%d", hostname, resolved[0], resolved[1], resolved[2], resolved[3])

		var resp bytes.Buffer
		resp.Write(reqCopy)
		b := resp.Bytes()
		b[2] = 0x81                           // QR=1, RD=1
		b[3] = 0x80                           // RA=1, RCODE=0
		binary.BigEndian.PutUint16(b[6:8], 1) // ANCOUNT=1
		binary.BigEndian.PutUint16(b[8:10], 0)
		binary.BigEndian.PutUint16(b[10:12], 0)
		// Answer: pointer to name (0xC00C), Type A (1), Class IN (1), TTL 60, RDLEN 4, IPv4
		ans := []byte{0xC0, 0x0C, 0x00, 0x01, 0x00, 0x01, 0x00, 0x00, 0x00, 0x3C, 0x00, 0x04, resolved[0], resolved[1], resolved[2], resolved[3]}
		resp.Write(ans)
		n.sendUDPLocked(port, dstIP, 53, srcIP, srcPort, resp.Bytes())
	}()
}

func (n *VirtualNet) resolveHostLocked(ip [4]byte) string {
	if h, ok := n.dnsMap[ip]; ok && h != "" {
		return h
	}
	return fmt.Sprintf("%d.%d.%d.%d", ip[0], ip[1], ip[2], ip[3])
}

func (n *VirtualNet) bridgeOutboundUDP(port uint32, srcIP [4]byte, srcPort uint16, dstIP [4]byte, dstPort uint16, host string, payload []byte) {
	conn, err := net.DialTimeout("udp", fmt.Sprintf("%s:%d", host, dstPort), 2*time.Second)
	if err != nil {
		return
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := conn.Write(payload); err != nil {
		return
	}
	buf := make([]byte, 1400)
	got, err := conn.Read(buf)
	if err != nil || got <= 0 {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.sendUDPLocked(port, dstIP, dstPort, srcIP, srcPort, buf[:got])
}

func (n *VirtualNet) handleTCPLocked(port uint32, srcIP, dstIP [4]byte, tcp []byte) {
	if len(tcp) < 20 {
		return
	}
	srcPort := binary.BigEndian.Uint16(tcp[0:2])
	dstPort := binary.BigEndian.Uint16(tcp[2:4])
	seq := binary.BigEndian.Uint32(tcp[4:8])
	ack := binary.BigEndian.Uint32(tcp[8:12])
	dataOff := int(tcp[12]>>4) * 4
	flags := tcp[13]
	if dataOff < 20 || dataOff > len(tcp) {
		return
	}
	payload := tcp[dataOff:]
	key := tcpFlowKey{guestPort: srcPort, dstIP: dstIP, dstPort: dstPort}

	const (
		flagFIN = 0x01
		flagSYN = 0x02
		flagRST = 0x04
		flagPSH = 0x08
		flagACK = 0x10
	)

	// Case 1: Check if this matches an inbound HTTP tester or LAN Port Forwarder connection (host -> board)
	inKey := tcpFlowKey{guestPort: srcPort, dstIP: srcIP, dstPort: dstPort}
	if f, ok := n.flows[inKey]; ok && f.inbound {
		if flags&flagRST != 0 {
			f.closed = true
			delete(n.flows, inKey)
			if f.synCh != nil && !f.synDone {
				f.synDone = true
				select {
				case f.synCh <- fmt.Errorf("connection refused by board"):
				default:
				}
			}
			f.closeWriter(true)
			if f.onDone != nil {
				f.onDone(f.respBuf.String())
			}
			return
		}
		if flags&flagSYN != 0 && flags&flagACK != 0 {
			f.guestNext = seq + 1
			f.hostSeq = ack
			n.sendTCPLocked(f.port, virtualGatewayIP, f.key.dstPort, f.guestIP, f.key.guestPort, f.hostSeq, f.guestNext, flagACK, nil)
			if f.synCh != nil && !f.synDone {
				f.synDone = true
				select {
				case f.synCh <- nil:
				default:
				}
			}
			return
		}
		if len(payload) > 0 {
			f.guestNext = seq + uint32(len(payload))
			n.sendTCPLocked(f.port, virtualGatewayIP, f.key.dstPort, f.guestIP, f.key.guestPort, f.hostSeq, f.guestNext, flagACK, nil)
			if f.conn != nil {
				f.enqueueWrite(payload)
			} else {
				f.respBuf.Write(payload)
			}
		}
		if flags&flagFIN != 0 {
			f.guestNext = seq + uint32(len(payload)) + 1
			n.sendTCPLocked(f.port, virtualGatewayIP, f.key.dstPort, f.guestIP, f.key.guestPort, f.hostSeq, f.guestNext, flagFIN|flagACK, nil)
			f.closed = true
			delete(n.flows, inKey)
			// Graceful CloseWrite after all queued response chunks finish writing!
			f.closeWriter(false)
			if f.onDone != nil {
				f.onDone(f.respBuf.String())
			}
		}
		return
	}

	// Case 2: Outbound TCP from board -> real host network!
	if flags&flagSYN != 0 && flags&flagACK == 0 {
		if !n.settings.BridgeHostNet {
			n.sendTCPLocked(port, dstIP, dstPort, srcIP, srcPort, 0, seq+1, flagRST|flagACK, nil)
			n.logfLocked("TCP blocked (Host Bridge OFF): %d.%d.%d.%d:%d", dstIP[0], dstIP[1], dstIP[2], dstIP[3], dstPort)
			return
		}
		n.nextISN += 64000
		f := &tcpFlow{
			key:       key,
			port:      port,
			guestIP:   srcIP,
			guestMAC:  n.guestMAC,
			hostSeq:   n.nextISN,
			guestNext: seq + 1,
		}
		n.flows[key] = f
		host := n.resolveHostLocked(dstIP)
		n.logfLocked("TCP connect %s:%d", host, dstPort)
		go n.dialOutboundTCP(f, host, dstPort)
		return
	}

	f, ok := n.flows[key]
	if !ok {
		return
	}
	if flags&flagRST != 0 {
		f.closed = true
		f.closeWriter(true)
		delete(n.flows, key)
		return
	}
	if len(payload) > 0 {
		f.guestNext = seq + uint32(len(payload))
		n.sendTCPLocked(f.port, dstIP, dstPort, srcIP, srcPort, f.hostSeq, f.guestNext, flagACK, nil)
		f.enqueueWrite(payload)
	}
	if flags&flagFIN != 0 {
		f.guestNext = seq + uint32(len(payload)) + 1
		n.sendTCPLocked(f.port, dstIP, dstPort, srcIP, srcPort, f.hostSeq, f.guestNext, flagFIN|flagACK, nil)
		f.closed = true
		f.closeWriter(false)
		delete(n.flows, key)
	}
}

func (n *VirtualNet) dialOutboundTCP(f *tcpFlow, host string, dstPort uint16) {
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("%s:%d", host, dstPort), 4*time.Second)
	n.mu.Lock()
	if err != nil || f.closed {
		n.sendTCPLocked(f.port, f.key.dstIP, f.key.dstPort, f.guestIP, f.key.guestPort, f.hostSeq, f.guestNext, 0x14, nil)
		delete(n.flows, f.key)
		n.logfLocked("TCP failed %s:%d (%v)", host, dstPort, err)
		n.mu.Unlock()
		if conn != nil {
			_ = conn.Close()
		}
		return
	}
	f.conn = conn
	f.startWriter()
	// Send SYN+ACK
	n.sendTCPLocked(f.port, f.key.dstIP, f.key.dstPort, f.guestIP, f.key.guestPort, f.hostSeq, f.guestNext, 0x12, nil)
	f.hostSeq++
	n.mu.Unlock()

	buf := make([]byte, 1200)
	for {
		got, rerr := conn.Read(buf)
		if got > 0 {
			chunk := append([]byte(nil), buf[:got]...)
			n.mu.Lock()
			if !f.closed {
				n.sendTCPLocked(f.port, f.key.dstIP, f.key.dstPort, f.guestIP, f.key.guestPort, f.hostSeq, f.guestNext, 0x18, chunk)
				f.hostSeq += uint32(len(chunk))
			}
			n.mu.Unlock()
		}
		if rerr != nil {
			n.mu.Lock()
			if !f.closed {
				if rerr == io.EOF {
					n.sendTCPLocked(f.port, f.key.dstIP, f.key.dstPort, f.guestIP, f.key.guestPort, f.hostSeq, f.guestNext, 0x11, nil)
				} else {
					n.sendTCPLocked(f.port, f.key.dstIP, f.key.dstPort, f.guestIP, f.key.guestPort, f.hostSeq, f.guestNext, 0x14, nil)
				}
				f.closed = true
				delete(n.flows, f.key)
			}
			n.mu.Unlock()
			_ = conn.Close()
			return
		}
	}
}

// SendUDP injects a manual UDP datagram from the Simulator Wi-Fi popover into the virtual board.
func (n *VirtualNet) SendUDP(dstPort uint16, payload []byte) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if !n.hasIP {
		return fmt.Errorf("board has no IP address yet")
	}
	n.sendUDPLocked(NetPortSTA, virtualGatewayIP, 40000, n.guestIP, dstPort, payload)
	n.logfLocked("Injected UDP -> %d.%d.%d.%d:%d (%d B)", n.guestIP[0], n.guestIP[1], n.guestIP[2], n.guestIP[3], dstPort, len(payload))
	return nil
}

// SendHTTP opens an inbound TCP connection to the board's HTTP server and sends an HTTP/1.1 request.
func (n *VirtualNet) SendHTTP(method, path, body string, port uint16) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if !n.hasIP {
		return fmt.Errorf("board has no IP address yet (wait for WiFi.begin DHCP)")
	}
	if port == 0 {
		port = 80
	}
	if method == "" {
		method = "GET"
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	n.nextISN += 64000
	srcPort := uint16(41000 + (n.nextISN/64000)%1000)
	key := tcpFlowKey{guestPort: port, dstIP: n.guestIP, dstPort: srcPort}
	f := &tcpFlow{
		key:      key,
		port:     NetPortSTA,
		guestIP:  n.guestIP,
		guestMAC: n.guestMAC,
		hostSeq:  n.nextISN,
		inbound:  true,
		onDone: func(raw string) {
			n.lastBody = raw
			if first, _, ok := strings.Cut(raw, "\r\n"); ok {
				n.lastHTTP = first
			} else if raw != "" {
				n.lastHTTP = raw[:min(len(raw), 60)]
			} else {
				n.lastHTTP = "Connection closed"
			}
			n.logfLocked("HTTP response: %s (%d B)", n.lastHTTP, len(raw))
		},
	}
	n.flows[key] = f
	n.lastHTTP = fmt.Sprintf("%s %s (pending…)", method, path)
	n.lastBody = ""

	// 1. Send SYN
	n.sendTCPLocked(NetPortSTA, virtualGatewayIP, srcPort, n.guestIP, port, f.hostSeq, 0, 0x02, nil)
	f.hostSeq++

	// 2. Schedule HTTP payload push slightly after SYN+ACK completes
	reqStr := fmt.Sprintf("%s %s HTTP/1.1\r\nHost: %d.%d.%d.%d\r\nConnection: close\r\n", method, path, n.guestIP[0], n.guestIP[1], n.guestIP[2], n.guestIP[3])
	if body != "" {
		reqStr += fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(body), body)
	} else {
		reqStr += "\r\n"
	}
	reqBytes := []byte(reqStr)
	go func() {
		time.Sleep(120 * time.Millisecond)
		n.mu.Lock()
		defer n.mu.Unlock()
		if !f.closed {
			n.sendTCPLocked(NetPortSTA, virtualGatewayIP, srcPort, f.guestIP, port, f.hostSeq, f.guestNext, 0x18, reqBytes)
			f.hostSeq += uint32(len(reqBytes))
		}
	}()
	n.logfLocked("HTTP %s http://%d.%d.%d.%d:%d%s", method, n.guestIP[0], n.guestIP[1], n.guestIP[2], n.guestIP[3], port, path)
	return nil
}

func (n *VirtualNet) sendIPv4Locked(port uint32, srcIP, dstIP [4]byte, proto byte, payload []byte) {
	ipLen := 20 + len(payload)
	frame := make([]byte, 14+ipLen)
	if dstIP == ([4]byte{255, 255, 255, 255}) {
		copy(frame[0:6], []byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF})
	} else {
		copy(frame[0:6], n.guestMAC[:])
	}
	copy(frame[6:12], virtualGatewayMAC[:])
	binary.BigEndian.PutUint16(frame[12:14], 0x0800)

	ip := frame[14:]
	ip[0] = 0x45
	binary.BigEndian.PutUint16(ip[2:4], uint16(ipLen))
	ip[8] = 64 // TTL
	ip[9] = proto
	copy(ip[12:16], srcIP[:])
	copy(ip[16:20], dstIP[:])
	binary.BigEndian.PutUint16(ip[10:12], inetChecksum(ip[:20]))
	copy(ip[20:], payload)
	n.enqueueLocked(port, frame)
}

func (n *VirtualNet) sendUDPLocked(port uint32, srcIP [4]byte, srcPort uint16, dstIP [4]byte, dstPort uint16, payload []byte) {
	udp := make([]byte, 8+len(payload))
	binary.BigEndian.PutUint16(udp[0:2], srcPort)
	binary.BigEndian.PutUint16(udp[2:4], dstPort)
	binary.BigEndian.PutUint16(udp[4:6], uint16(len(udp)))
	copy(udp[8:], payload)
	binary.BigEndian.PutUint16(udp[6:8], pseudoChecksum(srcIP, dstIP, 17, udp))
	n.sendIPv4Locked(port, srcIP, dstIP, 17, udp)
}

func (n *VirtualNet) sendTCPLocked(port uint32, srcIP [4]byte, srcPort uint16, dstIP [4]byte, dstPort uint16, seq, ack uint32, flags byte, payload []byte) {
	tcp := make([]byte, 20+len(payload))
	binary.BigEndian.PutUint16(tcp[0:2], srcPort)
	binary.BigEndian.PutUint16(tcp[2:4], dstPort)
	binary.BigEndian.PutUint32(tcp[4:8], seq)
	binary.BigEndian.PutUint32(tcp[8:12], ack)
	tcp[12] = 0x50 // 20 byte header
	tcp[13] = flags
	binary.BigEndian.PutUint16(tcp[14:16], 16384) // window
	copy(tcp[20:], payload)
	binary.BigEndian.PutUint16(tcp[16:18], pseudoChecksum(srcIP, dstIP, 6, tcp))
	n.sendIPv4Locked(port, srcIP, dstIP, 6, tcp)
}

func inetChecksum(b []byte) uint16 {
	var sum uint32
	for i := 0; i+1 < len(b); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(b[i : i+2]))
	}
	if len(b)&1 != 0 {
		sum += uint32(b[len(b)-1]) << 8
	}
	for sum > 0xFFFF {
		sum = (sum & 0xFFFF) + (sum >> 16)
	}
	return ^uint16(sum)
}

func pseudoChecksum(srcIP, dstIP [4]byte, proto byte, seg []byte) uint16 {
	var sum uint32
	sum += uint32(binary.BigEndian.Uint16(srcIP[0:2]))
	sum += uint32(binary.BigEndian.Uint16(srcIP[2:4]))
	sum += uint32(binary.BigEndian.Uint16(dstIP[0:2]))
	sum += uint32(binary.BigEndian.Uint16(dstIP[2:4]))
	sum += uint32(proto)
	sum += uint32(len(seg))
	for i := 0; i+1 < len(seg); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(seg[i : i+2]))
	}
	if len(seg)&1 != 0 {
		sum += uint32(seg[len(seg)-1]) << 8
	}
	for sum > 0xFFFF {
		sum = (sum & 0xFFFF) + (sum >> 16)
	}
	c := ^uint16(sum)
	if c == 0 && proto == 17 {
		return 0xFFFF
	}
	return c
}

// ---------------------------------------------------------------------------
// Virtual Bluetooth / BLE HCI Controller + Virtual Phone GATT Client
// ---------------------------------------------------------------------------

// BLECharacteristic represents one GATT characteristic discovered on the simulated board.
type BLECharacteristic struct {
	DeclHandle  uint16
	ValueHandle uint16
	Props       byte
	UUID        string
	LastValue   string
}

// BLEService represents one GATT service discovered on the simulated board.
type BLEService struct {
	StartHandle uint16
	EndHandle   uint16
	UUID        string
	Chars       []BLECharacteristic
}

// BTStatus snapshots live Bluetooth / BLE state for the Simulator Bluetooth popover.
type BTStatus struct {
	On          bool
	Advertising bool
	AdvName     string
	Address     string
	AdvServices []string
	Scanning    bool
	PhoneState  string // "off", "connected"
	Services    []BLEService
	Log         []string
}

// VirtualBT emulates an H4 HCI BLE controller + Virtual Phone GATT client for Lioslab's hci.rs.
type VirtualBT struct {
	mu           sync.Mutex
	on           bool
	addr         [6]byte
	advOn        bool
	advData      []byte
	scanResp     []byte
	scanOn       bool
	phoneConn    bool
	phoneHandle  uint16
	outQueue     [][]byte
	services     []BLEService
	pendingReadH uint16
	log          []string
}

// NewVirtualBT constructs a fresh virtual BLE HCI controller.
func NewVirtualBT() *VirtualBT {
	return &VirtualBT{
		addr:        [6]byte{0x01, 0x00, 0x4F, 0x49, 0x4C, 0xB8}, // LE order -> b8:4c:49:4f:00:01
		phoneHandle: 0x0040,
	}
}

// Reset resets the virtual Bluetooth controller state.
func (b *VirtualBT) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.on = false
	b.advOn = false
	b.advData = nil
	b.scanResp = nil
	b.scanOn = false
	b.phoneConn = false
	b.outQueue = nil
	b.services = nil
	b.pendingReadH = 0
	b.log = nil
}

func (b *VirtualBT) logfLocked(format string, args ...any) {
	line := fmt.Sprintf("[%s] %s", time.Now().Format("15:04:05"), fmt.Sprintf(format, args...))
	b.log = append(b.log, line)
	if len(b.log) > 120 {
		b.log = append([]string(nil), b.log[len(b.log)-100:]...)
	}
}

func (b *VirtualBT) pushLocked(pkt []byte) {
	if len(b.outQueue) >= 128 {
		b.outQueue = b.outQueue[1:]
	}
	cp := make([]byte, len(pkt))
	copy(cp, pkt)
	b.outQueue = append(b.outQueue, cp)
}

func (b *VirtualBT) pushCmdCompleteLocked(opcode uint16, params ...byte) {
	pkt := make([]byte, 6+len(params))
	pkt[0] = 0x04 // HCI Event
	pkt[1] = 0x0E // Command Complete
	pkt[2] = byte(3 + len(params))
	pkt[3] = 1 // Num HCI Command Packets
	binary.LittleEndian.PutUint16(pkt[4:6], opcode)
	copy(pkt[6:], params)
	b.pushLocked(pkt)
}

func (b *VirtualBT) pushEventLocked(code byte, params ...byte) {
	pkt := make([]byte, 3+len(params))
	pkt[0] = 0x04
	pkt[1] = code
	pkt[2] = byte(len(params))
	copy(pkt[3:], params)
	b.pushLocked(pkt)
}

func (b *VirtualBT) pushATTLocked(att []byte) {
	l2len := len(att)
	pkt := make([]byte, 9+l2len)
	pkt[0] = 0x02 // HCI ACL Data
	binary.LittleEndian.PutUint16(pkt[1:3], b.phoneHandle|0x2000)
	binary.LittleEndian.PutUint16(pkt[3:5], uint16(4+l2len))
	binary.LittleEndian.PutUint16(pkt[5:7], uint16(l2len))
	binary.LittleEndian.PutUint16(pkt[7:9], 0x0004) // ATT CID
	copy(pkt[9:], att)
	b.pushLocked(pkt)
}

// HandleBT processes one Lioslab hci.rs host_bt callback (Send / Recv / Reset).
func (b *VirtualBT) HandleBT(op uint32, data []byte) []byte {
	b.mu.Lock()
	defer b.mu.Unlock()

	switch op {
	case BtOpReset:
		b.on = false
		b.advOn = false
		b.phoneConn = false
		b.outQueue = nil
		b.logfLocked("HCI controller reset by MCU")
		return nil

	case BtOpRecv:
		if len(b.outQueue) == 0 {
			return nil
		}
		pkt := b.outQueue[0]
		b.outQueue = b.outQueue[1:]
		return pkt

	case BtOpSend:
		if len(data) < 4 {
			return nil
		}
		b.on = true
		switch data[0] {
		case 0x01: // HCI Command
			opcode := binary.LittleEndian.Uint16(data[1:3])
			plen := int(data[3])
			params := data[4:]
			if len(params) > plen {
				params = params[:plen]
			}
			b.handleHCICmdLocked(opcode, params)
		case 0x02: // HCI ACL Data (from board -> virtual phone)
			if len(data) >= 9 {
				l2len := int(binary.LittleEndian.Uint16(data[5:7]))
				cid := binary.LittleEndian.Uint16(data[7:9])
				if cid == 0x0004 && len(data) >= 9+l2len {
					b.handleATTFromBoardLocked(data[9 : 9+l2len])
				}
			}
		}
		return nil
	}
	return nil
}

func (b *VirtualBT) handleHCICmdLocked(opcode uint16, p []byte) {
	switch opcode {
	case 0x0C03: // HCI Reset
		b.advOn = false
		b.phoneConn = false
		b.services = nil
		b.logfLocked("BLE HCI initialized")
		b.pushCmdCompleteLocked(opcode, 0x00)
	case 0x1001: // Read Local Version Info
		b.pushCmdCompleteLocked(opcode, 0x00, 9, 0, 0, 9, 0xE5, 0x02, 0, 0)
	case 0x1002: // Read Local Supported Commands
		var cmds [65]byte
		for i := 1; i < len(cmds); i++ {
			cmds[i] = 0xFF
		}
		b.pushCmdCompleteLocked(opcode, cmds[:]...)
	case 0x1003: // Read Local Supported Features
		b.pushCmdCompleteLocked(opcode, 0x00, 0xFF, 0xFF, 0x8F, 0xFE, 0xDB, 0xFF, 0x5B, 0x87)
	case 0x1005: // Read Buffer Size
		b.pushCmdCompleteLocked(opcode, 0x00, 0xFB, 0x00, 0x40, 0x08, 0x00, 0x04, 0x00)
	case 0x1009: // Read BD_ADDR
		b.pushCmdCompleteLocked(opcode, 0x00, b.addr[0], b.addr[1], b.addr[2], b.addr[3], b.addr[4], b.addr[5])
	case 0x2002: // LE Read Buffer Size
		b.pushCmdCompleteLocked(opcode, 0x00, 0xFB, 0x00, 0x08)
	case 0x2003: // LE Read Local Supported Features
		b.pushCmdCompleteLocked(opcode, 0x00, 0x3F, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00)
	case 0x2007: // LE Read Advertising Channel TX Power
		b.pushCmdCompleteLocked(opcode, 0x00, 0x00)
	case 0x2008: // LE Set Advertising Data
		if len(p) >= 1 {
			n := int(p[0])
			if n > len(p)-1 {
				n = len(p) - 1
			}
			b.advData = append([]byte(nil), p[1:1+n]...)
		}
		b.pushCmdCompleteLocked(opcode, 0x00)
	case 0x2009: // LE Set Scan Response Data
		if len(p) >= 1 {
			n := int(p[0])
			if n > len(p)-1 {
				n = len(p) - 1
			}
			b.scanResp = append([]byte(nil), p[1:1+n]...)
		}
		b.pushCmdCompleteLocked(opcode, 0x00)
	case 0x200A: // LE Set Advertising Enable
		if len(p) >= 1 {
			b.advOn = p[0] != 0
			if b.advOn {
				name, _ := parseAdvFields(b.advData, b.scanResp)
				if name == "" {
					name = "(unnamed)"
				}
				b.logfLocked("Advertising started: %s", name)
			} else {
				b.logfLocked("Advertising stopped")
			}
		}
		b.pushCmdCompleteLocked(opcode, 0x00)
	case 0x200C: // LE Set Scan Enable
		if len(p) >= 1 {
			b.scanOn = p[0] != 0
		}
		b.pushCmdCompleteLocked(opcode, 0x00)
	case 0x2018: // LE Rand
		b.pushCmdCompleteLocked(opcode, 0x00, 0x42, 0x13, 0x37, 0x99, 0xAB, 0xCD, 0xEF, 0x01)
	case 0x201C: // LE Read Supported States
		b.pushCmdCompleteLocked(opcode, 0x00, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x03, 0x00, 0x00)
	default:
		// Acknowledge any other standard HCI / LE command cleanly with Status=0x00 (Success)
		b.pushCmdCompleteLocked(opcode, 0x00)
	}
}

func (b *VirtualBT) handleATTFromBoardLocked(att []byte) {
	if len(att) == 0 {
		return
	}
	switch att[0] {
	case 0x11: // ATT Read By Group Type Response (Primary Services)
		if len(att) < 2 {
			return
		}
		elLen := int(att[1])
		if elLen < 6 {
			return
		}
		var maxEnd uint16
		for off := 2; off+elLen <= len(att); off += elLen {
			startH := binary.LittleEndian.Uint16(att[off : off+2])
			endH := binary.LittleEndian.Uint16(att[off+2 : off+4])
			u := formatUUIDLE(att[off+4 : off+elLen])
			b.services = append(b.services, BLEService{StartHandle: startH, EndHandle: endH, UUID: u})
			if endH > maxEnd {
				maxEnd = endH
			}
		}
		if maxEnd > 0 && maxEnd < 0xFFFF {
			b.requestPrimaryServicesLocked(maxEnd + 1)
		} else {
			b.requestCharacteristicsLocked(0x0001)
		}

	case 0x09: // ATT Read By Type Response (Characteristics)
		if len(att) < 2 {
			return
		}
		elLen := int(att[1])
		if elLen < 7 {
			return
		}
		var maxH uint16
		for off := 2; off+elLen <= len(att); off += elLen {
			declH := binary.LittleEndian.Uint16(att[off : off+2])
			props := att[off+2]
			valH := binary.LittleEndian.Uint16(att[off+3 : off+5])
			u := formatUUIDLE(att[off+5 : off+elLen])
			ch := BLECharacteristic{DeclHandle: declH, ValueHandle: valH, Props: props, UUID: u}
			for i := range b.services {
				if declH >= b.services[i].StartHandle && declH <= b.services[i].EndHandle {
					b.services[i].Chars = append(b.services[i].Chars, ch)
					break
				}
			}
			if declH > maxH {
				maxH = declH
			}
		}
		if maxH > 0 && maxH < 0xFFFF {
			b.requestCharacteristicsLocked(maxH + 1)
		}

	case 0x01: // ATT Error Response (e.g. Attribute Not Found -> end of discovery phase)
		if len(att) >= 5 && att[4] == 0x0A {
			if att[1] == 0x10 {
				b.requestCharacteristicsLocked(0x0001)
			} else if att[1] == 0x08 {
				b.logfLocked("GATT discovery complete (%d services)", len(b.services))
			}
		}

	case 0x0B: // ATT Read Response
		val := formatBLEValue(att[1:])
		for i := range b.services {
			for j := range b.services[i].Chars {
				if b.services[i].Chars[j].ValueHandle == b.pendingReadH {
					b.services[i].Chars[j].LastValue = val
				}
			}
		}
		b.logfLocked("GATT Read 0x%04x = %s", b.pendingReadH, val)

	case 0x1B: // ATT Handle Value Notification
		if len(att) >= 3 {
			vh := binary.LittleEndian.Uint16(att[1:3])
			val := formatBLEValue(att[3:])
			for i := range b.services {
				for j := range b.services[i].Chars {
					if b.services[i].Chars[j].ValueHandle == vh {
						b.services[i].Chars[j].LastValue = val
					}
				}
			}
			b.logfLocked("GATT Notify 0x%04x = %s", vh, val)
		}

	case 0x13: // ATT Write Response
		b.logfLocked("GATT Write OK")
	}
}

func (b *VirtualBT) requestPrimaryServicesLocked(startH uint16) {
	req := make([]byte, 7)
	req[0] = 0x10 // Read By Group Type Request
	binary.LittleEndian.PutUint16(req[1:3], startH)
	binary.LittleEndian.PutUint16(req[3:5], 0xFFFF)
	binary.LittleEndian.PutUint16(req[5:7], 0x2800) // Primary Service UUID
	b.pushATTLocked(req)
}

func (b *VirtualBT) requestCharacteristicsLocked(startH uint16) {
	req := make([]byte, 7)
	req[0] = 0x08 // Read By Type Request
	binary.LittleEndian.PutUint16(req[1:3], startH)
	binary.LittleEndian.PutUint16(req[3:5], 0xFFFF)
	binary.LittleEndian.PutUint16(req[5:7], 0x2803) // Characteristic Declaration UUID
	b.pushATTLocked(req)
}

// ConnectPhone simulates a virtual smartphone connecting to the advertising BLE board and discovering GATT services.
func (b *VirtualBT) ConnectPhone() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.phoneConn {
		return
	}
	b.phoneConn = true
	b.services = nil
	// HCI LE Meta Event (0x3E), Subevent 0x01 (LE Connection Complete)
	ev := []byte{
		0x01, // Subevent: LE Connection Complete
		0x00, // Status: Success
		byte(b.phoneHandle), byte(b.phoneHandle >> 8),
		0x01,                               // Role: Peripheral (board is peripheral)
		0x01,                               // Peer Address Type: Random
		0x99, 0x00, 0x4F, 0x49, 0x4C, 0xC2, // Virtual Phone MAC
		0x18, 0x00, // Conn Interval 30ms
		0x00, 0x00, // Latency 0
		0xC8, 0x00, // Supervision Timeout 2s
		0x00, // Master Clock Accuracy
	}
	b.pushEventLocked(0x3E, ev...)
	b.requestPrimaryServicesLocked(0x0001)
	b.logfLocked("Virtual Phone connected (handle 0x%04x)", b.phoneHandle)
}

// DisconnectPhone disconnects the virtual smartphone from the BLE board.
func (b *VirtualBT) DisconnectPhone() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.phoneConn {
		return
	}
	b.phoneConn = false
	// HCI Disconnection Complete Event (0x05)
	b.pushEventLocked(0x05, 0x00, byte(b.phoneHandle), byte(b.phoneHandle>>8), 0x13)
	b.logfLocked("Virtual Phone disconnected")
}

// ReadCharacteristic sends an ATT Read Request to the connected BLE board.
func (b *VirtualBT) ReadCharacteristic(valHandle uint16) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.phoneConn {
		return
	}
	b.pendingReadH = valHandle
	req := []byte{0x0A, byte(valHandle), byte(valHandle >> 8)}
	b.pushATTLocked(req)
}

// WriteCharacteristic sends an ATT Write Request to the connected BLE board.
func (b *VirtualBT) WriteCharacteristic(valHandle uint16, payload []byte) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.phoneConn {
		return
	}
	req := make([]byte, 3+len(payload))
	req[0] = 0x12 // Write Request
	binary.LittleEndian.PutUint16(req[1:3], valHandle)
	copy(req[3:], payload)
	b.pushATTLocked(req)
	b.logfLocked("GATT Write 0x%04x <- %s", valHandle, formatBLEValue(payload))
}

// Status returns a UI-safe snapshot of virtual Bluetooth state.
func (b *VirtualBT) Status() BTStatus {
	b.mu.Lock()
	defer b.mu.Unlock()
	name, svcs := parseAdvFields(b.advData, b.scanResp)
	phone := "off"
	if b.phoneConn {
		phone = "connected"
	}
	addrStr := fmt.Sprintf("%02x:%02x:%02x:%02x:%02x:%02x",
		b.addr[5], b.addr[4], b.addr[3], b.addr[2], b.addr[1], b.addr[0])
	svcCopy := make([]BLEService, len(b.services))
	for i, s := range b.services {
		cp := s
		cp.Chars = append([]BLECharacteristic(nil), s.Chars...)
		svcCopy[i] = cp
	}
	logCopy := append([]string(nil), b.log...)
	return BTStatus{
		On:          b.on,
		Advertising: b.advOn,
		AdvName:     name,
		Address:     addrStr,
		AdvServices: svcs,
		Scanning:    b.scanOn,
		PhoneState:  phone,
		Services:    svcCopy,
		Log:         logCopy,
	}
}

func parseAdvFields(adv, scan []byte) (string, []string) {
	var all []byte
	all = append(all, adv...)
	all = append(all, scan...)
	name := ""
	var svcs []string
	for i := 0; i+1 < len(all) && all[i] > 0; {
		fl := int(all[i])
		if i+1+fl > len(all) {
			break
		}
		typ := all[i+1]
		val := all[i+2 : i+1+fl]
		switch typ {
		case 0x08, 0x09:
			name = string(val)
		case 0x02, 0x03:
			for j := 0; j+2 <= len(val); j += 2 {
				svcs = append(svcs, formatUUIDLE(val[j:j+2]))
			}
		case 0x06, 0x07:
			for j := 0; j+16 <= len(val); j += 16 {
				svcs = append(svcs, formatUUIDLE(val[j:j+16]))
			}
		}
		i += fl + 1
	}
	return name, svcs
}

func formatUUIDLE(le []byte) string {
	rev := make([]byte, len(le))
	for i := range le {
		rev[len(le)-1-i] = le[i]
	}
	h := hex.EncodeToString(rev)
	if len(h) == 32 {
		return fmt.Sprintf("%s-%s-%s-%s-%s", h[0:8], h[8:12], h[12:16], h[16:20], h[20:32])
	}
	return "0x" + strings.ToUpper(h)
}

func formatBLEValue(b []byte) string {
	if len(b) == 0 {
		return "(empty)"
	}
	printable := true
	for _, c := range b {
		if c < 0x20 || c > 0x7E {
			printable = false
			break
		}
	}
	if printable {
		return fmt.Sprintf("%q (%s)", string(b), hex.EncodeToString(b))
	}
	return "0x" + hex.EncodeToString(b)
}

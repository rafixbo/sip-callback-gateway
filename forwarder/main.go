package main

// Router UDP forwarder: SIP from frpc goes to Trunk:5060, and after the
// SIPMEDIA control packet, RTP goes to the Trunk media address. All egress uses the BD IP.
import (
	"bytes"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ipMu     sync.Mutex
	publicIP string
	ipAt     time.Time
)

func egressIP() string {
	ipMu.Lock()
	defer ipMu.Unlock()
	if publicIP != "" && time.Since(ipAt) < 5*time.Minute {
		return publicIP
	}
	client := &http.Client{Timeout: 8 * time.Second}
	resp, err := client.Get("http://api.ipify.org")
	if err == nil {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		ip := strings.TrimSpace(string(body))
		if net.ParseIP(ip) != nil {
			publicIP, ipAt = ip, time.Now()
		}
	}
	return publicIP
}

func main() {
	conn, err := net.ListenUDP("udp", &net.UDPAddr{Port: 15060})
	if err != nil {
		log.Fatal(err)
	}
	trunk := &net.UDPAddr{IP: net.ParseIP("103.170.231.10"), Port: 5060}
	var mu sync.Mutex
	var client *net.UDPAddr
	var media *net.UDPAddr
	buf := make([]byte, 65535)
	for {
		n, src, err := conn.ReadFromUDP(buf)
		if err != nil {
			continue
		}
		data := append([]byte{}, buf[:n]...)
		mu.Lock()
		if src.Port == 5060 && src.IP.Equal(trunk.IP) {
			if client != nil {
				conn.WriteToUDP(data, client)
			}
			mu.Unlock()
			continue
		}
		if media != nil && src.IP.Equal(media.IP) && src.Port == media.Port {
			if client != nil {
				conn.WriteToUDP(data, client)
			}
			mu.Unlock()
			continue
		}
		// client side (frpc)
		client = src
		if bytes.HasPrefix(data, []byte("SIPMEDIA ")) {
			parts := strings.Fields(string(data))
			if len(parts) == 3 {
				port, _ := strconv.Atoi(parts[2])
				media = &net.UDPAddr{IP: net.ParseIP(parts[1]), Port: port}
				log.Printf("media target %v", media)
			}
			mu.Unlock()
			continue
		}
		if n >= 12 && data[0]&0xC0 == 0x80 {
			if media != nil {
				conn.WriteToUDP(data, media)
			}
		} else {
			// media IP o BD dekhabe.
			if ip := egressIP(); ip != "" {
				data = bytes.ReplaceAll(data,
					[]byte("203.0.113.10:5060"), []byte(ip+":15060"))
				data = bytes.ReplaceAll(data,
					[]byte("203.0.113.10"), []byte(ip))
				data = bytes.ReplaceAll(data,
					[]byte("m=audio 5060"), []byte("m=audio 15060"))
			}
			conn.WriteToUDP(data, trunk)
		}
		mu.Unlock()
	}
}

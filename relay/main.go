// UDP relay for VPS: bahirer SIP user -> VPS public IP -> WireGuard tunnel -> router engine.
// Listen ports: 5060 (SIP) + RTP range (default 10000-10100).
// Prottek client er jonno alada socket router er dike, reply ulta pothe fire.
package main

import (
	"fmt"
	"log"
	"net"
	"os"
	"strconv"
	"sync"
	"time"
)

type session struct {
	conn   *net.UDPConn
	client *net.UDPAddr
	seen   time.Time
}

var (
	routerIP   = env("ROUTER_IP", "10.77.0.2")
	mu         sync.Mutex
	sessions   = map[string]*session{}
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func relayPort(port int) {
	ln, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4zero, Port: port})
	if err != nil {
		log.Printf("listen %d failed: %v", port, err)
		return
	}
	log.Printf("relay UDP :%d -> %s:%d", port, routerIP, port)
	buf := make([]byte, 65535)
	for {
		n, client, err := ln.ReadFromUDP(buf)
		if err != nil {
			continue
		}
		data := make([]byte, n)
		copy(data, buf[:n])
		key := fmt.Sprintf("%d|%s", port, client.String())
		mu.Lock()
		sess, ok := sessions[key]
		if !ok {
			conn, err := net.DialUDP("udp", nil,
				&net.UDPAddr{IP: net.ParseIP(routerIP), Port: port})
			if err != nil {
				mu.Unlock()
				continue
			}
			sess = &session{conn: conn, client: client}
			sessions[key] = sess
			go func(sess *session, ln *net.UDPConn, key string) {
				rbuf := make([]byte, 65535)
				for {
					sess.conn.SetReadDeadline(time.Now().Add(120 * time.Second))
					m, err := sess.conn.Read(rbuf)
					if err != nil {
						mu.Lock()
						delete(sessions, key)
						mu.Unlock()
						sess.conn.Close()
						return
					}
					ln.WriteToUDP(rbuf[:m], sess.client)
				}
			}(sess, ln, key)
		}
		sess.seen = time.Now()
		mu.Unlock()
		sess.conn.Write(data)
	}
}

func main() {
	log.SetFlags(log.LstdFlags)
	rtpBase, _ := strconv.Atoi(env("RTP_BASE", "10000"))
	rtpMax, _ := strconv.Atoi(env("RTP_MAX", "10100"))
	go relayPort(5060)
	for p := rtpBase; p <= rtpMax; p++ {
		go relayPort(p)
	}
	log.Printf("SIP relay cholche (router %s, RTP %d-%d)", routerIP, rtpBase, rtpMax)
	select {}
}

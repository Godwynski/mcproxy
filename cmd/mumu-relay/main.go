// Command mumu-relay runs inside MuMu (via adb shell) and forwards Minecraft's
// 127.0.0.1:19135 traffic to the proxy on the Windows host at 10.0.2.2:19132.
package main

import (
	"flag"
	"log"
	"net"

	"mcproxy/internal/udprelay"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:19135", "address Minecraft connects to")
	to := flag.String("to", "10.0.2.2:19132", "proxy address on the host")
	flag.Parse()
	up, err := net.ResolveUDPAddr("udp", *to)
	if err != nil {
		log.Fatal(err)
	}
	conn, err := net.ListenPacket("udp", *listen)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("relaying %s -> %s", conn.LocalAddr(), up)
	log.Fatal(udprelay.Serve(conn, up, log.Printf))
}

// romweb serves a local dashboard for interactive ROM execution.
package main

import (
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"time"
)

const tickInterval = 20 * time.Millisecond

func main() {
	romPath := flag.String("rom", "rom/firmware.bin", "decoded 128 KiB firmware")
	configPath := flag.String("config", "rom/configuration.bin", "32 KiB EEPROM image")
	port := flag.Int("port", 8765, "loopback HTTP port (0 picks a free port)")
	service := flag.Bool("service", false, "hold the service contact on initial reset")
	flash := flag.Bool("flash", false, "attach the two-image flash")
	rtcWake := flag.Bool("rtc-wake", true, "enable the experimental RTC alarm cold-boot and scanner input 8 model")
	flag.Parse()

	rom := readImage(*romPath)
	config := readImage(*configPath)
	lab, err := newLab(rom, config, *service, *flash)
	if err != nil {
		log.Fatal(err)
	}
	if *rtcWake {
		lab.rtcWake = true
		lab.configureRTCWake(lab.phone)
	}
	listener, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(*port)))
	if err != nil {
		log.Fatal(err)
	}
	addr := listener.Addr().String()
	srv := &http.Server{
		Handler: lab.handler(addr), ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 5 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second,
	}
	go func() {
		tick := time.NewTicker(tickInterval)
		defer tick.Stop()
		for range tick.C {
			lab.tick()
		}
	}()
	log.Printf("ROM dashboard: http://%s", addr)
	log.Fatal(srv.Serve(listener))
}

func readImage(path string) []byte {
	image, err := os.ReadFile(path)
	if err != nil {
		log.Fatalf("%v (see rom/README.md for preparing images)", err)
	}
	return image
}

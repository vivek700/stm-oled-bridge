package main

import (
	"bufio"
	"fmt"
	"log"
	"os/exec"
	"strings"
	"time"

	"go.bug.st/serial"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/mem"
	"github.com/shirou/gopsutil/v4/net"
	"github.com/shirou/gopsutil/v4/sensors"
)

const (
	Interval = 600 * time.Millisecond

	PortName = "/dev/ttyACM0"
	BaudRate = 115200
	// Connection attempt parameters
	RetryDelay = 2 * time.Second
)

var lastNetIoStat *net.IOCountersStat
var lastTime time.Time

// Global port instance
var serialPort serial.Port

func main() {
	// --- 1. Initial Serial Port Initialization ---
	connectSerial()

	defer serialPort.Close()

	// --- 2. Monitoring Logic ---
	const GIGABYTE = 1024.0 * 1024.0 * 1024.0

	ticker := time.NewTicker(Interval)
	defer ticker.Stop()

	fmt.Println("--- System Monitoring Started ---")

	for range ticker.C {

		// Initialize variables
		var cpuTemp, nvmeTemp float64
		var cpuTempFound, nvmeTempFound bool

		// --- Retrieve Temperatures ---
		temps, err := sensors.SensorsTemperatures()
		if err != nil && len(temps) == 0 {
			log.Printf("Error getting temperatures: %v", err)
			continue
		}

		for _, t := range temps {
			key := strings.ToLower(t.SensorKey)
			if !cpuTempFound && (strings.Contains(key, "coretemp") || strings.Contains(key, "package id 0")) {
				cpuTemp = t.Temperature
				cpuTempFound = true
			}

			if !nvmeTempFound && strings.Contains(key, "nvme") {
				nvmeTemp = t.Temperature
				nvmeTempFound = true
			}
		}

		// --- CPU Usage ---
		cpuPercent, err := cpu.Percent(0, false)
		if err != nil {
			log.Printf("Error getting CPU percent: %v", err)
			continue
		}

		// --- Memory Usage ---
		vMem, err := mem.VirtualMemory()
		if err != nil {
			log.Printf("Error getting virtual memory: %v", err)
			continue
		}

		netRxSpeed, netTxSpeed, err := getNetworkSpeed()
		if err != nil {
			log.Printf("Error getting network speed: %v", err)
		}
		//
		// fmt.Printf("Net Rx Speed:     %.2f Mbps\n", netRxSpeed)
		// fmt.Printf("Net Tx Speed:     %.2f Mbps\n", netTxSpeed)

		usedGB := float64(vMem.Used) / GIGABYTE
		availableGB := float64(vMem.Available) / GIGABYTE

		// Print to console
		// fmt.Printf("CPU Package Temp: %.1f °C\n", cpuTemp)
		// fmt.Printf("ACPITZ Temp:      %.1f °C\n", acpitzTemp)
		// fmt.Printf("NVME Temp:        %.1f °C\n", nvmeTemp)
		// fmt.Printf("CPU Usage:        %.1f %%\n", cpuPercent[0])
		// fmt.Printf("Used RAM:         %.2f GB\n", usedGB)
		// fmt.Printf("Available RAM:    %.2f GB\n", availableGB)
		//
		// --- Prepare and Send Data (7 values) ---
		dataPacket := fmt.Sprintf("%.1f,%.1f,%.1f,%.2f,%.2f,%.2f,%.2f",
			cpuTemp,
			nvmeTemp,
			cpuPercent[0],
			usedGB,
			availableGB,
			netRxSpeed,
			netTxSpeed,
		)

		sendToSTM32(dataPacket)
	}
}

func connectSerial() {
	if serialPort != nil {
		serialPort.Close() // this also stops the old readKnob
		serialPort = nil
	}
	log.Printf("Waiting for %s...", PortName)
	for {
		port, err := serial.Open(PortName, &serial.Mode{BaudRate: BaudRate})
		if err == nil {
			serialPort = port
			log.Println("Connected")
			go readKnob(port)
			return
		}
		time.Sleep(RetryDelay)
	}
}

// readKnob handles U/D/M lines from the board; exits when the port closes
func readKnob(port serial.Port) {
	const sink = "@DEFAULT_AUDIO_SINK@"
	lines := bufio.NewScanner(port)
	for lines.Scan() {
		var args []string
		switch strings.TrimSpace(lines.Text()) {
		case "U":
			args = []string{"set-volume", "-l", "1.0", sink, "1%+"}
		case "D":
			args = []string{"set-volume", sink, "1%-"}
		case "M":
			args = []string{"set-mute", sink, "toggle"}
		default:
			continue
		}
		if err := exec.Command("wpctl", args...).Run(); err != nil {
			log.Println("wpctl:", err)
		}
	}
	if err := lines.Err(); err != nil {
		log.Println("serial read:", err)
	}
}

func sendToSTM32(data string) {
	if _, err := serialPort.Write([]byte(data + "\n")); err != nil {
		log.Printf("Write failed: %v", err)
		connectSerial() // the next tick sends fresh data
	}
}

func getNetworkSpeed() (float64, float64, error) {
	stats, err := net.IOCounters(false)
	if err != nil {
		return 0, 0, err
	}
	currentNetIoStat := stats[0]
	currentTime := time.Now()

	if lastNetIoStat == nil {
		lastNetIoStat = &currentNetIoStat
		lastTime = currentTime
		return 0, 0, nil
	}

	timeDiff := currentTime.Sub(lastTime).Seconds()
	rxDiff := float64(currentNetIoStat.BytesRecv - lastNetIoStat.BytesRecv)
	txDiff := float64(currentNetIoStat.BytesSent - lastNetIoStat.BytesSent)

	// 1 Byte/s = 8 bits/s. 1 Megabit = 1,000,000 bits.
	// Speed in Mbps = (Bytes/sec * 8) / 1,000,000

	rxSpeedMbps := (rxDiff / timeDiff) * 8 / 1000000
	txSpeedMbps := (txDiff / timeDiff) * 8 / 1000000

	lastNetIoStat = &currentNetIoStat
	lastTime = currentTime

	return rxSpeedMbps, txSpeedMbps, nil
}

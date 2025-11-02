package main

import (
	"fmt"
	"log"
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
	MaxRetries = 10
	RetryDelay = 2 * time.Second
)

var lastNetIoStat *net.IOCountersStat
var lastTime time.Time

// Global port instance
var serialPort serial.Port

func connectSerial() {
	mode := &serial.Mode{BaudRate: BaudRate}
	var err error

	for i := 0; i < MaxRetries; i++ {
		log.Printf("Attempting to open serial port %s (Attempt %d/%d)...", PortName, i+1, MaxRetries)

		// Close any existing, failed port before trying to open a new one
		if serialPort != nil {
			serialPort.Close()
			serialPort = nil // Set to nil so subsequent checks know it's not open
		}

		serialPort, err = serial.Open(PortName, mode)
		if err == nil {
			log.Printf("Successfully opened serial port %s at %d baud.", PortName, BaudRate)
			return
		}

		log.Printf("Error opening port: %v. Retrying in %v...", err, RetryDelay)
		time.Sleep(RetryDelay)
	}

	log.Fatalf("FATAL: Could not open serial port %s after %d attempts.", PortName, MaxRetries)
}

func sendToSTM32(data string) {

	if serialPort == nil {
		log.Println("Serial port is not connected. Attempting initial connection or reconnection...")
		connectSerial()
	}

	// Add a newline to mark the end of the packet
	fullPacket := data + "\n"

	// Write loop: try sending, if it fails, attempt reconnection before giving up.
	for attempt := 0; attempt < 2; attempt++ {
		n, err := serialPort.Write([]byte(fullPacket))

		if err == nil {
			// Success: Break the loop and return
			numValues := strings.Count(data, ",") + 1
			log.Printf("Sent %d bytes (%d values) to STM32: %s", n, numValues, data)
			return
		}

		// Failure: Log error and attempt to reconnect
		log.Printf("Error writing to serial port: %v. Attempting to reconnect...", err)
		connectSerial()
	}

	// If we reach here, the write failed even after a reconnection attempt.
	log.Println("CRITICAL: Failed to send data after reconnection attempt. Continuing to monitor, but serial output may be halted.")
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
		fmt.Println(strings.Repeat("-", 35))

		// Initialize variables
		var cpuTemp, nvmeTemp float64
		var cpuTempFound, nvmeTempFound bool

		// --- Retrieve Temperatures ---
		temps, err := sensors.SensorsTemperatures()
		if err != nil {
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

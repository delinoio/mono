// SPDX-License-Identifier: FSL-1.1-ALv2

package sysinfo

import (
	"bufio"
	"errors"
	"os"
	"strconv"
	"strings"
)

func memoryBytes() (uint64, error) { return memoryField("MemTotal:") }
func memoryField(key string) (uint64, error) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) >= 2 && fields[0] == key {
			kib, err := strconv.ParseUint(fields[1], 10, 64)
			if err != nil {
				return 0, err
			}
			return kib << 10, nil
		}
	}
	return 0, errors.New("sysinfo: " + key + " missing from /proc/meminfo")
}

func availableBytes() (uint64, error) { return memoryField("MemAvailable:") }

func readCPU() cpuTimes {
	f, err := os.Open("/proc/stat")
	if err != nil {
		return cpuTimes{}
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	if !sc.Scan() {
		return cpuTimes{}
	}
	fields := strings.Fields(sc.Text())
	if len(fields) < 9 || fields[0] != "cpu" {
		return cpuTimes{}
	}
	var result cpuTimes
	// Stop after steal. The two guest counters are already in user and nice.
	for i, field := range fields[1:9] {
		ticks, err := strconv.ParseUint(field, 10, 64)
		if err != nil {
			return cpuTimes{}
		}
		result.total += ticks
		if i == 3 || i == 4 {
			result.idle += ticks
		}
	}
	return result
}

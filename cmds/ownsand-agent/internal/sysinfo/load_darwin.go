// SPDX-License-Identifier: FSL-1.1-ALv2

package sysinfo

/*
#include <mach/mach.h>
static kern_return_t cpu_ticks(host_cpu_load_info_t cpu) {
 mach_port_t host = mach_host_self();
 mach_msg_type_number_t count = HOST_CPU_LOAD_INFO_COUNT;
 kern_return_t result = host_statistics(host, HOST_CPU_LOAD_INFO, (host_info_t)cpu, &count);
 mach_port_deallocate(mach_task_self(), host);
 return result;
}
static kern_return_t available_pages(vm_statistics64_t vm) {
 mach_port_t host = mach_host_self();
 mach_msg_type_number_t count = HOST_VM_INFO64_COUNT;
 kern_return_t result = host_statistics64(host, HOST_VM_INFO64, (host_info64_t)vm, &count);
 mach_port_deallocate(mach_task_self(), host);
 return result;
}
*/
import "C"

import (
	"errors"
	"os"
)

func readCPU() cpuTimes {
	var info C.host_cpu_load_info_data_t
	if C.cpu_ticks(&info) != C.KERN_SUCCESS {
		return cpuTimes{}
	}
	result := cpuTimes{idle: uint64(info.cpu_ticks[C.CPU_STATE_IDLE])}
	for _, ticks := range info.cpu_ticks {
		result.total += uint64(ticks)
	}
	return result
}

func availableBytes() (uint64, error) {
	var info C.vm_statistics64_data_t
	if C.available_pages(&info) != C.KERN_SUCCESS {
		return 0, errors.New("host_statistics64 failed")
	}
	return (uint64(info.free_count) + uint64(info.inactive_count)) * uint64(os.Getpagesize()), nil
}

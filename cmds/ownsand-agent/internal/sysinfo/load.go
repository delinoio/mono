// SPDX-License-Identifier: FSL-1.1-ALv2

package sysinfo

import (
	"math/bits"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// LoadSampler belongs to one channel. Only its heartbeat sender samples
// again after the initial report.
type LoadSampler struct {
	previous cpuTimes
}

type cpuTimes struct{ idle, total uint64 }

func (s *LoadSampler) Sample() *ownsandv1.HostLoad {
	load := &ownsandv1.HostLoad{CpuBusyPerMille: s.busy(readCPU())}
	if available, err := availableBytes(); err == nil {
		mib := int64(available >> 20)
		load.AvailableMemoryMib = &mib
	}
	return load
}

func (s *LoadSampler) busy(current cpuTimes) *uint32 {
	last := s.previous
	s.previous = current
	if last.total == 0 || current.total <= last.total || current.idle < last.idle {
		return nil
	}
	total, idle := current.total-last.total, current.idle-last.idle
	if idle > total {
		return nil
	}
	hi, lo := bits.Mul64(total-idle, 1000)
	share, _ := bits.Div64(hi, lo, total)
	v := uint32(share)
	return &v
}

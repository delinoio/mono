// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import "context"

func (p *DataPlane) CheckStreams(ctx context.Context) { p.checkStreams(ctx) }

// SPDX-License-Identifier: Apache-2.0
pub mod telemetry;
type Result<T> = std::result::Result<T, crate::error::CommandError>;

// SPDX-License-Identifier: Apache-2.0

//! The third-party services that a connection can use.

use serde::{Deserialize, Serialize};

/// Stable service IDs of the project contract. The vault, the relay events and
/// the frontend use the same values.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, PartialOrd, Ord, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum ServiceId {
    Sentry,
    Glitchtip,
    Grafana,
    Cloudflare,
    Posthog,
    Supabase,
    SearchConsole,
    Firebase,
}

impl ServiceId {
    pub const ALL: [Self; 8] = [
        Self::Sentry,
        Self::Glitchtip,
        Self::Grafana,
        Self::Cloudflare,
        Self::Posthog,
        Self::Supabase,
        Self::SearchConsole,
        Self::Firebase,
    ];

    pub const fn as_str(self) -> &'static str {
        match self {
            Self::Sentry => "sentry",
            Self::Glitchtip => "glitchtip",
            Self::Grafana => "grafana",
            Self::Cloudflare => "cloudflare",
            Self::Posthog => "posthog",
            Self::Supabase => "supabase",
            Self::SearchConsole => "search_console",
            Self::Firebase => "firebase",
        }
    }

    /// How a connection names the server of the service.
    pub const fn server_requirement(self) -> ServerRequirement {
        match self {
            Self::Sentry => ServerRequirement::Region,
            Self::Glitchtip | Self::Grafana => ServerRequirement::Url,
            Self::Posthog => ServerRequirement::RegionOrUrl,
            _ => ServerRequirement::None,
        }
    }

    /// Sign-in methods in the order in which the frontend offers them.
    pub fn sign_in_methods(self) -> Vec<SignInOption> {
        let methods: &[SignInMethod] = match self {
            Self::Sentry => &[SignInMethod::DeviceAuthorization, SignInMethod::Token],
            Self::Cloudflare => &[SignInMethod::Browser, SignInMethod::Token],
            Self::Glitchtip | Self::Grafana | Self::Posthog | Self::Supabase => {
                &[SignInMethod::Token]
            }
            Self::SearchConsole | Self::Firebase => &[SignInMethod::Browser],
        };

        methods
            .iter()
            .map(|&method| SignInOption {
                method,
                available: self.is_available(method),
            })
            .collect()
    }

    /// Whether this build can use `method` for the service. The build has no
    /// OAuth client yet, so only tokens work.
    pub fn is_available(self, method: SignInMethod) -> bool {
        match method {
            SignInMethod::Token => !matches!(self, Self::SearchConsole | Self::Firebase),
            SignInMethod::Browser | SignInMethod::DeviceAuthorization => false,
        }
    }
}

/// What a connection must say about the server of its service.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
#[serde(rename_all = "kebab-case")]
pub enum ServerRequirement {
    /// The service has one fixed address.
    None,
    /// The user selects a region.
    Region,
    /// The user enters the server URL.
    Url,
    /// The user selects a region or enters a server URL.
    RegionOrUrl,
}

/// How a user gives the app access to a service.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
#[serde(rename_all = "kebab-case")]
pub enum SignInMethod {
    /// A token that the user creates at the service and pastes.
    Token,
    /// OAuth in the system browser with PKCE.
    Browser,
    /// OAuth device authorization with a user code.
    DeviceAuthorization,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct SignInOption {
    pub method: SignInMethod,
    /// `false` when this build has no OAuth client for the method. The frontend
    /// hides the method then.
    pub available: bool,
}

/// One entry of the `services_list` result.
#[derive(Debug, Clone, PartialEq, Eq, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct ServiceInfo {
    pub service_id: ServiceId,
    pub server: ServerRequirement,
    pub sign_in_methods: Vec<SignInOption>,
}

pub fn catalog() -> Vec<ServiceInfo> {
    ServiceId::ALL
        .into_iter()
        .map(|service_id| ServiceInfo {
            service_id,
            server: service_id.server_requirement(),
            sign_in_methods: service_id.sign_in_methods(),
        })
        .collect()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn serialized_ids_match_the_stable_names() {
        for service in ServiceId::ALL {
            assert_eq!(
                serde_json::to_value(service).expect("service ID serializes"),
                service.as_str()
            );
        }
    }

    #[test]
    fn catalog_reports_unavailable_sign_in_methods() {
        let catalog = serde_json::to_value(catalog()).expect("catalog serializes");

        assert_eq!(
            catalog[0],
            serde_json::json!({
                "serviceId": "sentry",
                "server": "region",
                "signInMethods": [
                    { "method": "device-authorization", "available": false },
                    { "method": "token", "available": true },
                ],
            })
        );
        assert_eq!(catalog[4]["server"], "region-or-url");
        assert_eq!(
            catalog[7]["signInMethods"],
            serde_json::json!([{ "method": "browser", "available": false }])
        );
    }
}

// SPDX-License-Identifier: Apache-2.0

//! Messages that the relay sends to a device, in a stream or in a push.

use std::collections::HashMap;

use serde::{Deserialize, Deserializer};
use uuid::Uuid;

const MAX_TITLE_CHARS: usize = 120;

/// An event of a service.
#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Event {
    pub event_id: Uuid,
    pub connection_id: Uuid,
    /// Untrusted text of the service in the form that [`clean`] returns.
    #[serde(deserialize_with = "clean_text")]
    pub title: String,
}

/// Asks the app to read these connections.
#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct CheckRequest {
    pub check_id: Uuid,
    #[serde(default)]
    pub connection_ids: Vec<Uuid>,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Message {
    /// The connection works.
    Keepalive,
    Event(Event),
    Check(CheckRequest),
    /// A message that this app version cannot read.
    Unknown,
}

fn clean_text<'de, D: Deserializer<'de>>(deserializer: D) -> Result<String, D::Error> {
    String::deserialize(deserializer).map(|text| clean(&text))
}

impl Message {
    /// Reads the values of a push. The relay contract defines the keys.
    #[cfg_attr(
        not(test),
        expect(
            dead_code,
            reason = "the mobile host projects do not receive pushes yet"
        )
    )]
    pub fn from_push(data: &HashMap<String, String>) -> Self {
        let text = |key: &str| data.get(key).map(String::as_str);
        let id = |key: &str| Uuid::parse_str(text(key)?).ok();
        let read = || match text("kind")? {
            "event" => Some(Self::Event(Event {
                event_id: id("event_id")?,
                connection_id: id("connection_id")?,
                title: clean(text("title")?),
            })),
            "check" => Some(Self::Check(CheckRequest {
                check_id: id("check_id")?,
                connection_ids: text("connection_ids")?
                    .split(',')
                    .map(Uuid::parse_str)
                    .collect::<Result<_, _>>()
                    .ok()?,
            })),
            _ => None,
        };
        read().unwrap_or(Self::Unknown)
    }
}

/// Returns untrusted text on one line, without control characters and without
/// characters that change the direction of the text around them. The relay does
/// the same, but the app does not depend on it.
pub fn clean(text: &str) -> String {
    let is_reordering = |c: char| {
        matches!(
            c,
            '\u{61c}' | '\u{200e}' | '\u{200f}' | '\u{202a}'..='\u{202e}' | '\u{2066}'..='\u{2069}'
        )
    };
    let words: Vec<String> = text
        .split(|c: char| c.is_whitespace() || c.is_control())
        .map(|word| word.chars().filter(|&c| !is_reordering(c)).collect())
        .filter(|word: &String| !word.is_empty())
        .collect();
    let line = words.join(" ");
    if line.chars().count() <= MAX_TITLE_CHARS {
        return line;
    }
    let mut short: String = line.chars().take(MAX_TITLE_CHARS - 1).collect();
    short.push('…');
    short
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::relay::testing::ID;

    fn push(values: &[(&str, &str)]) -> Message {
        let data = values
            .iter()
            .map(|(key, value)| ((*key).to_owned(), (*value).to_owned()))
            .collect();
        Message::from_push(&data)
    }

    #[test]
    fn reads_the_messages_of_a_push() {
        let id = Uuid::parse_str(ID).unwrap();

        assert_eq!(
            push(&[
                ("kind", "event"),
                ("event_id", ID),
                ("service_id", "sentry"),
                ("connection_id", ID),
                ("event_type", "EVENT_TYPE_ISSUE_ALERT"),
                ("title", "Broken\nline"),
                ("received_at", "2026-12-25T00:00:00Z"),
            ]),
            Message::Event(Event {
                event_id: id,
                connection_id: id,
                title: "Broken line".to_owned(),
            })
        );
        assert_eq!(
            push(&[
                ("kind", "check"),
                ("check_id", ID),
                ("connection_ids", &format!("{ID},{ID}")),
            ]),
            Message::Check(CheckRequest {
                check_id: id,
                connection_ids: vec![id, id],
            })
        );
    }

    #[test]
    fn an_unreadable_push_is_unknown() {
        for values in [
            &[][..],
            &[("kind", "future")],
            &[("kind", "event"), ("event_id", ID), ("title", "a")],
            &[("kind", "check"), ("check_id", ID), ("connection_ids", "a")],
        ] {
            assert_eq!(push(values), Message::Unknown);
        }
    }

    #[test]
    fn cleans_untrusted_text() {
        assert_eq!(clean("  a\r\n\tb\u{202e}c\u{0} d "), "a bc d");
        assert_eq!(clean(&"x".repeat(120)).chars().count(), 120);
        let long = clean(&"x".repeat(121));
        assert_eq!(long.chars().count(), 120);
        assert!(long.ends_with('…'));
    }
}

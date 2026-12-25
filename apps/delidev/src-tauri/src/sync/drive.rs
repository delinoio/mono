// SPDX-License-Identifier: Apache-2.0

//! The copy in the application data folder of the user's Google Drive.
//!
//! - <https://developers.google.com/workspace/drive/api/guides/appdata>
//! - <https://developers.google.com/workspace/drive/api/guides/manage-uploads>
//!
//! Every request needs only the scope `drive.appdata`.

use reqwest::Method;
use serde::Deserialize;
use serde_json::json;
use url::Url;
use uuid::Uuid;

use crate::{
    error::CommandError,
    http::{Body, Endpoint, HttpClient, Request, Response},
    secret::Secret,
};

const FILE_NAME: &str = "delidev-vault.json";
const CONTENT_TYPE: &str = "application/json";
const FIELDS: &str = "id,headRevisionId";

/// A copy without its content.
#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct RemoteFile {
    pub id: String,
    /// Changes with the content.
    pub head_revision_id: String,
}

#[derive(Clone)]
pub struct Drive {
    pub http: HttpClient,
    pub endpoint: Endpoint,
    pub access_token: Secret,
}

impl Drive {
    async fn send(
        &self,
        method: Method,
        url: Url,
        body: Option<Body>,
    ) -> Result<Response, CommandError> {
        self.http
            .send(Request {
                method,
                url,
                allow_http: self.endpoint.allow_http,
                credential: Some(&self.access_token),
                body,
            })
            .await
    }

    fn url(&self, path: &[&str], query: &[(&str, &str)]) -> Result<Url, CommandError> {
        let mut url = self.endpoint.path(path)?;
        url.query_pairs_mut().extend_pairs(query);
        Ok(url)
    }

    /// The email address of the account. The user confirms it before the
    /// deletion of the copy.
    pub async fn account(&self) -> Result<String, CommandError> {
        #[derive(Deserialize)]
        struct About {
            user: User,
        }
        #[derive(Deserialize)]
        #[serde(rename_all = "camelCase")]
        struct User {
            email_address: String,
        }

        let url = self.url(
            &["drive", "v3", "about"],
            &[("fields", "user(emailAddress)")],
        )?;
        let about: About = self.send(Method::GET, url, None).await?.json()?;
        Ok(about.user.email_address)
    }

    /// Lists the copies, the oldest one first. Drive accepts two files with one
    /// name, for example when two devices create the copy at the same time.
    /// Every device uses the oldest one.
    pub async fn list(&self) -> Result<Vec<RemoteFile>, CommandError> {
        #[derive(Deserialize)]
        #[serde(rename_all = "camelCase")]
        struct List {
            #[serde(default)]
            files: Vec<Listed>,
            next_page_token: Option<String>,
        }
        #[derive(Deserialize)]
        #[serde(rename_all = "camelCase")]
        struct Listed {
            #[serde(flatten)]
            file: RemoteFile,
            created_time: String,
        }

        let query = format!("name = '{FILE_NAME}' and trashed = false");
        let mut files = Vec::new();
        let mut page_token: Option<String> = None;
        loop {
            let mut url = self.url(
                &["drive", "v3", "files"],
                &[
                    ("spaces", "appDataFolder"),
                    ("q", &query),
                    (
                        "fields",
                        "nextPageToken,files(id,headRevisionId,createdTime)",
                    ),
                ],
            )?;
            if let Some(token) = &page_token {
                url.query_pairs_mut().append_pair("pageToken", token);
            }
            let page: List = self.send(Method::GET, url, None).await?.json()?;
            files.extend(page.files);
            page_token = page.next_page_token;
            if page_token.is_none() {
                break;
            }
        }
        // RFC 3339 times in UTC sort as text. The ID decides between equal
        // ones.
        files.sort_by(|a, b| (&a.created_time, &a.file.id).cmp(&(&b.created_time, &b.file.id)));
        Ok(files.into_iter().map(|listed| listed.file).collect())
    }

    pub async fn read(&self, id: &str) -> Result<Vec<u8>, CommandError> {
        let url = self.url(&["drive", "v3", "files", id], &[("alt", "media")])?;
        Ok(self.send(Method::GET, url, None).await?.into_bytes())
    }

    pub async fn metadata(&self, id: &str) -> Result<RemoteFile, CommandError> {
        let url = self.url(&["drive", "v3", "files", id], &[("fields", FIELDS)])?;
        self.send(Method::GET, url, None).await?.json()
    }

    pub async fn create(&self, content: &[u8]) -> Result<RemoteFile, CommandError> {
        let metadata = json!({
            "name": FILE_NAME,
            "parents": ["appDataFolder"],
            "mimeType": CONTENT_TYPE,
        });
        // The content is JSON with Base64, so it cannot contain the boundary.
        let boundary = format!("delidev-{}", Uuid::now_v7());
        let mut body = format!(
            "--{boundary}\r\nContent-Type: application/json; \
             charset=UTF-8\r\n\r\n{metadata}\r\n--{boundary}\r\nContent-Type: \
             {CONTENT_TYPE}\r\n\r\n"
        )
        .into_bytes();
        body.extend_from_slice(content);
        body.extend_from_slice(format!("\r\n--{boundary}--\r\n").as_bytes());

        let url = self.url(
            &["upload", "drive", "v3", "files"],
            &[("uploadType", "multipart"), ("fields", FIELDS)],
        )?;
        let content_type = format!("multipart/related; boundary={boundary}");
        self.send(Method::POST, url, Some(Body::Bytes { content_type, body }))
            .await?
            .json()
    }

    /// Replaces the content. Drive has no conditional write, so the caller
    /// checks the revision immediately before this.
    pub async fn replace(&self, id: &str, content: Vec<u8>) -> Result<RemoteFile, CommandError> {
        let url = self.url(
            &["upload", "drive", "v3", "files", id],
            &[("uploadType", "media"), ("fields", FIELDS)],
        )?;
        let body = Body::Bytes {
            content_type: CONTENT_TYPE.to_owned(),
            body: content,
        };
        self.send(Method::PATCH, url, Some(body)).await?.json()
    }

    /// Files in the application data folder have no trash.
    pub async fn delete(&self, id: &str) -> Result<(), CommandError> {
        let url = self.url(&["drive", "v3", "files", id], &[])?;
        self.send(Method::DELETE, url, None).await.map(drop)
    }
}

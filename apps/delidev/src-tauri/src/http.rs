// SPDX-License-Identifier: Apache-2.0

//! The HTTP client that all services share.

use std::{borrow::Cow, error::Error, io, time::Duration};

use reqwest::{
    Method, StatusCode,
    header::{AUTHORIZATION, CONTENT_TYPE, HeaderMap, HeaderValue, RETRY_AFTER},
    redirect,
};
use serde::de::DeserializeOwned;
use serde_json::Value;
use url::Url;

use crate::{
    error::{CommandError, ErrorCode, Field},
    secret::Secret,
    vault::now_ms,
};

const USER_AGENT: &str = concat!("DeliDev/", env!("CARGO_PKG_VERSION"));
const MAX_REDIRECTS: usize = 5;
const MAX_RELATIVE_RESET_SECONDS: u64 = 24 * 60 * 60;

/// Bounds of one request.
#[derive(Debug, Clone, Copy)]
pub struct Limits {
    pub connect_timeout: Duration,
    /// Time for the complete request, including the body.
    pub total_timeout: Duration,
    pub max_body_bytes: usize,
}

impl Default for Limits {
    fn default() -> Self {
        Self {
            connect_timeout: Duration::from_secs(10),
            total_timeout: Duration::from_secs(30),
            max_body_bytes: 8 * 1024 * 1024,
        }
    }
}

/// The address of a service API.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Endpoint {
    /// Ends with a slash.
    pub url: Url,
    /// The user accepted the HTTP warning for this address.
    pub allow_http: bool,
}

impl Endpoint {
    pub fn https(url: &str) -> Self {
        Self {
            url: Url::parse(url).expect("a built-in service address is a valid URL"),
            allow_http: false,
        }
    }

    /// Appends path segments. Each one is escaped, so a value from the frontend
    /// or from a service cannot select another path.
    ///
    /// An empty segment, `.` and `..` are errors. Without this check, a missing
    /// ID could turn a request for one resource into a request for all of them.
    pub fn path(&self, segments: &[&str]) -> Result<Url, CommandError> {
        if segments
            .iter()
            .any(|segment| matches!(*segment, "" | "." | ".."))
        {
            return Err(CommandError::invalid(Field::Resource));
        }
        let mut url = self.url.clone();
        url.path_segments_mut()
            .map_err(|()| ErrorCode::Internal)?
            .pop_if_empty()
            .extend(segments);
        Ok(url)
    }

    /// Like [`Self::path`], with the trailing slash that some APIs need.
    pub fn directory(&self, segments: &[&str]) -> Result<Url, CommandError> {
        let mut url = self.path(segments)?;
        url.path_segments_mut()
            .map_err(|()| ErrorCode::Internal)?
            .push("");
        Ok(url)
    }
}

/// One request to a service.
pub struct Request<'a> {
    pub method: Method,
    pub url: Url,
    pub allow_http: bool,
    /// Sent as a bearer token.
    pub credential: Option<&'a Secret>,
    pub body: Option<Body>,
}

pub enum Body {
    Json(Value),
    /// Encoded as `application/x-www-form-urlencoded`.
    Form(String),
    /// The message of a unary Connect RPC.
    Rpc(Value),
    /// The enveloped message of a streaming Connect RPC.
    RpcStream(Vec<u8>),
    Bytes {
        content_type: String,
        body: Vec<u8>,
    },
}

impl Body {
    /// Returns the content type and the bytes.
    fn encode(self) -> (Cow<'static, str>, Vec<u8>) {
        let (content_type, body) = match self {
            Self::Bytes { content_type, body } => return (content_type.into(), body),
            Self::Json(value) | Self::Rpc(value) => {
                ("application/json", value.to_string().into_bytes())
            }
            Self::Form(form) => ("application/x-www-form-urlencoded", form.into_bytes()),
            Self::RpcStream(message) => ("application/connect+json", message),
        };
        (content_type.into(), body)
    }
}

/// A response with any status, for a protocol that explains a failure in the
/// body.
pub struct AnyResponse {
    pub status: StatusCode,
    pub response: Response,
}

/// The answer to a form request, also when the service rejected it.
pub struct FormResponse {
    pub success: bool,
    response: Response,
}

impl FormResponse {
    pub fn json<T: DeserializeOwned>(&self) -> Result<T, CommandError> {
        self.response.json()
    }
}

/// A response with a success status.
#[derive(Debug)]
pub struct Response {
    pub headers: HeaderMap,
    body: Vec<u8>,
}

impl Response {
    pub fn json<T: DeserializeOwned>(&self) -> Result<T, CommandError> {
        serde_json::from_slice(&self.body).map_err(|_| ErrorCode::UnreadableResponse.into())
    }

    pub fn into_bytes(self) -> Vec<u8> {
        self.body
    }
}

#[derive(Clone)]
pub struct HttpClient {
    /// Follows redirects inside one origin.
    read: reqwest::Client,
    /// Follows no redirect, because a redirect can turn a change into a `GET`
    /// that looks like a success.
    write: reqwest::Client,
    limits: Limits,
}

impl HttpClient {
    /// Fails when the operating system has no trusted certificates.
    pub fn new(limits: Limits) -> Result<Self, CommandError> {
        // An error means that a provider is already installed.
        let _ = rustls::crypto::ring::default_provider().install_default();
        let client = |policy| {
            platform_roots(reqwest::Client::builder())
                .user_agent(USER_AGENT)
                .referer(false)
                .connect_timeout(limits.connect_timeout)
                .timeout(limits.total_timeout)
                .redirect(policy)
                .build()
                .map_err(|_| ErrorCode::TlsFailed)
        };
        Ok(Self {
            read: client(same_origin_policy())?,
            write: client(redirect::Policy::none())?,
            limits,
        })
    }

    pub async fn send(&self, request: Request<'_>) -> Result<Response, CommandError> {
        let response = self.start(request).await?;
        check_status(response.status(), response.headers())?;
        self.read_body(response).await
    }

    /// Sends a form without a credential in the header. OAuth servers explain a
    /// rejection in the body of the statuses 400 and 401.
    pub async fn post_form(
        &self,
        url: Url,
        allow_http: bool,
        fields: &[(&str, &str)],
    ) -> Result<FormResponse, CommandError> {
        let form = url::form_urlencoded::Serializer::new(String::new())
            .extend_pairs(fields)
            .finish();
        let response = self
            .start(Request {
                method: Method::POST,
                url,
                allow_http,
                credential: None,
                body: Some(Body::Form(form)),
            })
            .await?;
        let status = response.status();
        if !matches!(status, StatusCode::BAD_REQUEST | StatusCode::UNAUTHORIZED) {
            check_status(status, response.headers())?;
        }
        Ok(FormResponse {
            success: status.is_success(),
            response: self.read_body(response).await?,
        })
    }

    /// Returns the response also when the server rejected the request.
    pub async fn send_any(&self, request: Request<'_>) -> Result<AnyResponse, CommandError> {
        let response = self.start(request).await?;
        Ok(AnyResponse {
            status: response.status(),
            response: self.read_body(response).await?,
        })
    }

    /// Starts a request whose response has no end in the normal time. The
    /// caller limits the time between two parts of the body.
    pub async fn open(
        &self,
        request: Request<'_>,
        total_timeout: Duration,
    ) -> Result<reqwest::Response, CommandError> {
        let headers = tokio::time::timeout(
            self.limits.total_timeout,
            self.start_with(request, Some(total_timeout)),
        );
        headers.await.map_err(|_| ErrorCode::TimedOut)?
    }

    async fn start(&self, request: Request<'_>) -> Result<reqwest::Response, CommandError> {
        self.start_with(request, None).await
    }

    async fn start_with(
        &self,
        request: Request<'_>,
        total_timeout: Option<Duration>,
    ) -> Result<reqwest::Response, CommandError> {
        match request.url.scheme() {
            "https" => {}
            "http" if request.allow_http => {}
            _ => return Err(ErrorCode::InsecureHttpNotAccepted.into()),
        }
        let client = if request.method == Method::GET {
            &self.read
        } else {
            &self.write
        };
        let mut builder = client.request(request.method, request.url);
        if let Some(credential) = request.credential {
            let mut value = HeaderValue::from_str(&format!("Bearer {}", credential.expose()))
                .map_err(|_| ErrorCode::Internal)?;
            value.set_sensitive(true);
            builder = builder.header(AUTHORIZATION, value);
        }
        if let Some(timeout) = total_timeout {
            builder = builder.timeout(timeout);
        }
        if let Some(body) = request.body {
            if matches!(body, Body::Rpc(_) | Body::RpcStream(_)) {
                builder = builder.header("connect-protocol-version", "1");
            }
            let (content_type, body) = body.encode();
            builder = builder
                .header(CONTENT_TYPE, content_type.as_ref())
                .body(body);
        }
        builder.send().await.map_err(classify)
    }

    async fn read_body(&self, mut response: reqwest::Response) -> Result<Response, CommandError> {
        let headers = std::mem::take(response.headers_mut());
        let mut body = Vec::new();
        while let Some(chunk) = response.chunk().await.map_err(classify)? {
            if body.len() + chunk.len() > self.limits.max_body_bytes {
                return Err(ErrorCode::ResponseTooLarge.into());
            }
            body.extend_from_slice(&chunk);
        }
        Ok(Response { headers, body })
    }
}

/// Selects the trusted certificates. Every platform except Android uses the
/// certificates of the operating system.
fn platform_roots(builder: reqwest::ClientBuilder) -> reqwest::ClientBuilder {
    #[cfg(target_os = "android")]
    let builder = builder.tls_certs_only(
        webpki_root_certs::TLS_SERVER_ROOT_CERTS
            .iter()
            .filter_map(|root| reqwest::Certificate::from_der(root).ok()),
    );
    builder
}

/// Another origin would receive the credential, or data that the service meant
/// for the first origin. `stop` returns the redirect response, which
/// `check_status` rejects.
fn same_origin_policy() -> redirect::Policy {
    redirect::Policy::custom(|attempt| {
        let same_origin = attempt
            .previous()
            .last()
            .is_some_and(|previous| previous.origin() == attempt.url().origin());
        if same_origin && attempt.previous().len() <= MAX_REDIRECTS {
            attempt.follow()
        } else {
            attempt.stop()
        }
    })
}

pub fn check_status(status: StatusCode, headers: &HeaderMap) -> Result<(), CommandError> {
    let code = match status.as_u16() {
        200..=299 => return Ok(()),
        300..=399 => ErrorCode::RedirectRefused,
        401 => ErrorCode::CredentialExpired,
        403 => ErrorCode::PermissionDenied,
        404 | 410 => ErrorCode::ResourceNotFound,
        429 => {
            return Err(CommandError {
                retry_after_ms: retry_after_ms(headers, now_ms()),
                ..ErrorCode::RateLimited.into()
            });
        }
        400..=499 => ErrorCode::RequestRejected,
        _ => ErrorCode::ServiceFailed,
    };
    Err(code.into())
}

/// Reads the wait time from `Retry-After` in seconds, from the reset time that
/// Sentry sends in seconds since the Unix epoch, or from the wait time that
/// Supabase sends in seconds.
fn retry_after_ms(headers: &HeaderMap, now_ms: u64) -> Option<u64> {
    let seconds = |value: &HeaderValue| value.to_str().ok()?.trim().parse::<u64>().ok();

    headers
        .get(RETRY_AFTER)
        .and_then(seconds)
        .map(|wait| wait.saturating_mul(1000))
        .or_else(|| {
            headers
                .get("x-sentry-rate-limit-reset")
                .and_then(seconds)
                .map(|reset| reset.saturating_mul(1000).saturating_sub(now_ms))
        })
        .or_else(|| {
            headers
                .get("x-ratelimit-reset")
                .and_then(seconds)
                // Other services use this name for a time since the epoch.
                .filter(|wait| *wait <= MAX_RELATIVE_RESET_SECONDS)
                .map(|wait| wait * 1000)
        })
}

pub fn classify(error: reqwest::Error) -> CommandError {
    let code = if error.is_timeout() {
        ErrorCode::TimedOut
    } else if error.is_builder() {
        ErrorCode::Internal
    } else if has_tls_cause(&error) {
        ErrorCode::TlsFailed
    } else if error.is_decode() {
        ErrorCode::UnreadableResponse
    } else {
        ErrorCode::Unreachable
    };
    code.into()
}

/// Searches the causes of an error for a TLS failure.
fn has_tls_cause(error: &(dyn Error + 'static)) -> bool {
    // `io::Error::source` skips the error that it wraps, and one can wrap
    // another.
    let wrapped = error
        .downcast_ref::<io::Error>()
        .and_then(io::Error::get_ref);

    error.is::<rustls::Error>()
        || wrapped.is_some_and(|inner| has_tls_cause(inner))
        || error.source().is_some_and(has_tls_cause)
}

#[cfg(test)]
pub mod testing {
    use std::{
        io::{BufRead, BufReader, Read, Write},
        net::TcpListener,
        sync::{Arc, Mutex},
        thread,
    };

    use super::*;

    /// What a fixture received.
    #[derive(Debug, Clone, PartialEq, Eq)]
    pub struct Received {
        /// Method and path with the query, for example `GET /a?b=c`.
        pub line: String,
        pub authorization: Option<String>,
        pub body: String,
    }

    /// A local HTTP server that sends the given raw responses in order.
    pub struct Fixture {
        pub url: Url,
        received: Arc<Mutex<Vec<Received>>>,
        hook: Arc<Mutex<Option<Hook>>>,
    }

    /// Runs before the answer to the request with this number.
    type Hook = (usize, Box<dyn FnOnce() + Send>);

    impl Fixture {
        pub fn new(responses: Vec<String>) -> Self {
            Self::with_url(|_| responses)
        }

        /// Lets the responses contain the URL of the fixture.
        pub fn with_url(responses: impl FnOnce(&Url) -> Vec<String>) -> Self {
            let listener = TcpListener::bind("127.0.0.1:0").unwrap();
            let address = listener.local_addr().unwrap();
            let url = Url::parse(&format!("http://{address}/")).unwrap();
            let responses = responses(&url);
            let received = Arc::new(Mutex::new(Vec::new()));
            let log = received.clone();
            let hook = Arc::new(Mutex::new(None::<Hook>));
            let next_hook = hook.clone();
            thread::spawn(move || {
                for (index, response) in responses.into_iter().enumerate() {
                    let (mut stream, _) = listener.accept().unwrap();
                    log.lock().unwrap().push(read_request(&stream));
                    let hook = next_hook.lock().unwrap().take_if(|hook| hook.0 == index);
                    if let Some((_, run)) = hook {
                        run();
                    }
                    // The client can close the connection before the end of an
                    // oversized body.
                    let _ = stream.write_all(response.as_bytes());
                }
            });
            Self {
                url,
                received,
                hook,
            }
        }

        /// Runs `hook` while the client waits for the answer to a request.
        pub fn during(&self, index: usize, hook: impl FnOnce() + Send + 'static) {
            *self.hook.lock().unwrap() = Some((index, Box::new(hook)));
        }

        pub fn received(&self) -> Vec<Received> {
            self.received.lock().unwrap().clone()
        }

        pub fn lines(&self) -> Vec<String> {
            self.received().into_iter().map(|item| item.line).collect()
        }
    }

    pub fn read_request(stream: &std::net::TcpStream) -> Received {
        let mut reader = BufReader::new(stream);
        let mut line = String::new();
        reader.read_line(&mut line).unwrap();
        let (mut authorization, mut length) = (None, 0);
        loop {
            let mut header = String::new();
            reader.read_line(&mut header).unwrap();
            let Some((name, value)) = header.trim_end().split_once(": ") else {
                break;
            };
            match name.to_ascii_lowercase().as_str() {
                "authorization" => authorization = Some(value.to_owned()),
                "content-length" => length = value.parse().unwrap(),
                _ => {}
            }
        }
        let mut body = vec![0; length];
        reader.read_exact(&mut body).unwrap();
        Received {
            line: line.trim_end().trim_end_matches(" HTTP/1.1").to_owned(),
            authorization,
            body: String::from_utf8(body).unwrap(),
        }
    }

    /// A raw response. `headers` are complete lines without line ends.
    pub fn respond(status: u16, headers: &[&str], body: &str) -> String {
        let headers: String = headers.iter().map(|line| format!("{line}\r\n")).collect();
        format!(
            "HTTP/1.1 {status} Status\r\nContent-Length: {}\r\nConnection: \
             close\r\n{headers}\r\n{body}",
            body.len()
        )
    }

    pub fn ok(body: Value) -> String {
        respond(200, &[], &body.to_string())
    }
}

#[cfg(test)]
mod tests {
    use serde_json::json;

    use super::{
        testing::{Fixture, ok, respond},
        *,
    };

    fn client() -> HttpClient {
        HttpClient::new(Limits {
            connect_timeout: Duration::from_millis(500),
            total_timeout: Duration::from_millis(500),
            max_body_bytes: 64,
        })
        .unwrap()
    }

    fn send(method: Method, url: &Url, allow_http: bool) -> Result<Response, CommandError> {
        send_from(&client(), method, url, allow_http)
    }

    fn send_from(
        client: &HttpClient,
        method: Method,
        url: &Url,
        allow_http: bool,
    ) -> Result<Response, CommandError> {
        tauri::async_runtime::block_on(client.send(Request {
            method,
            url: url.clone(),
            allow_http,
            credential: Some(&Secret::new("secret-token")),
            body: None,
        }))
    }

    fn get(responses: Vec<String>) -> (Fixture, Result<Response, CommandError>) {
        let fixture = Fixture::new(responses);
        let result = send(Method::GET, &fixture.url, true);
        (fixture, result)
    }

    fn code(result: Result<Response, CommandError>) -> ErrorCode {
        result.unwrap_err().code
    }

    #[test]
    fn sends_the_credential_as_a_bearer_token() {
        let (fixture, result) = get(vec![ok(json!([1]))]);

        assert_eq!(result.unwrap().json::<Vec<u8>>().unwrap(), vec![1]);
        assert_eq!(
            fixture.received()[0].authorization.as_deref(),
            Some("Bearer secret-token")
        );
    }

    #[test]
    fn http_without_an_accepted_warning_sends_nothing() {
        let fixture = Fixture::new(vec![ok(json!({}))]);

        assert_eq!(
            code(send(Method::GET, &fixture.url, false)),
            ErrorCode::InsecureHttpNotAccepted
        );
        assert!(fixture.received().is_empty());
    }

    #[test]
    fn follows_a_redirect_inside_the_origin() {
        let (fixture, result) = get(vec![respond(302, &["Location: /moved"], ""), ok(json!({}))]);

        assert!(result.is_ok());
        assert_eq!(fixture.lines(), ["GET /", "GET /moved"]);
        assert!(fixture.received()[1].authorization.is_some());
    }

    #[test]
    fn refuses_a_redirect_to_another_origin() {
        let other = Fixture::new(vec![ok(json!({}))]);

        // The port makes the origin different.
        let (_fixture, result) = get(vec![respond(
            307,
            &[&format!("Location: {}", other.url)],
            "",
        )]);

        assert_eq!(code(result), ErrorCode::RedirectRefused);
        assert!(other.received().is_empty());
    }

    #[test]
    fn a_change_follows_no_redirect_and_a_loop_ends() {
        let fixture = Fixture::new(vec![respond(302, &["Location: /moved"], ""), ok(json!({}))]);
        assert_eq!(
            code(send(Method::POST, &fixture.url, true)),
            ErrorCode::RedirectRefused
        );
        assert_eq!(fixture.lines(), ["POST /"]);

        let (looping, result) = get(vec![respond(302, &["Location: /"], ""); 10]);
        assert_eq!(code(result), ErrorCode::RedirectRefused);
        assert_eq!(looping.received().len(), MAX_REDIRECTS + 1);
    }

    #[test]
    fn maps_every_status_class() {
        for (status, expected) in [
            (304, ErrorCode::RedirectRefused),
            (400, ErrorCode::RequestRejected),
            (401, ErrorCode::CredentialExpired),
            (403, ErrorCode::PermissionDenied),
            (404, ErrorCode::ResourceNotFound),
            (410, ErrorCode::ResourceNotFound),
            (429, ErrorCode::RateLimited),
            (500, ErrorCode::ServiceFailed),
            (503, ErrorCode::ServiceFailed),
        ] {
            let status = StatusCode::from_u16(status).unwrap();
            assert_eq!(
                check_status(status, &HeaderMap::new()).unwrap_err().code,
                expected,
                "{status}"
            );
        }
    }

    #[test]
    fn reports_when_a_rate_limit_ends() {
        let (_fixture, result) = get(vec![respond(429, &["Retry-After: 7"], "")]);
        assert_eq!(result.unwrap_err().retry_after_ms, Some(7000));

        let mut headers = HeaderMap::new();
        assert_eq!(retry_after_ms(&headers, 0), None);
        headers.insert("x-sentry-rate-limit-reset", HeaderValue::from_static("12"));
        assert_eq!(retry_after_ms(&headers, 10_000), Some(2000));
        assert_eq!(retry_after_ms(&headers, 20_000), Some(0));
        // A date has no supported meaning here.
        headers.clear();
        headers.insert(
            RETRY_AFTER,
            HeaderValue::from_static("Fri, 25 Dec 2026 00:00:00 GMT"),
        );
        assert_eq!(retry_after_ms(&headers, 0), None);
    }

    #[test]
    fn rejects_large_and_unreadable_bodies() {
        let (_fixture, result) = get(vec![respond(200, &[], &"x".repeat(65))]);
        assert_eq!(code(result), ErrorCode::ResponseTooLarge);

        let (_fixture, result) = get(vec![respond(200, &[], "<html>")]);
        assert_eq!(
            result.unwrap().json::<Value>().unwrap_err().code,
            ErrorCode::UnreadableResponse
        );
    }

    #[test]
    fn separates_connection_tls_and_time_failures() {
        let listener = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
        let address = listener.local_addr().unwrap();
        // The listener accepts the connection and never answers.
        let silent = Url::parse(&format!("http://{address}/")).unwrap();
        assert_eq!(code(send(Method::GET, &silent, true)), ErrorCode::TimedOut);
        drop(listener);
        // Windows tries a closed port again for about two seconds, so this
        // check needs the normal limits.
        let patient = HttpClient::new(Limits::default()).unwrap();
        assert_eq!(
            code(send_from(&patient, Method::GET, &silent, true)),
            ErrorCode::Unreachable
        );

        // `Fixture` parses a TLS handshake as an endless request line, so this
        // server only answers with plain text.
        let listener = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
        let address = listener.local_addr().unwrap();
        std::thread::spawn(move || {
            let (mut stream, _) = listener.accept().unwrap();
            let _ = io::Write::write_all(&mut stream, b"HTTP/1.1 400 Bad Request\r\n\r\n");
            // Unread data would reset the connection before the client reads
            // the answer.
            let _ = io::copy(&mut stream, &mut io::sink());
        });
        let plain = Url::parse(&format!("https://{address}/")).unwrap();
        assert_eq!(code(send(Method::GET, &plain, false)), ErrorCode::TlsFailed);
    }

    #[test]
    fn paths_escape_values_and_reject_missing_ones() {
        let endpoint = Endpoint::https("https://example.test/api/");

        assert_eq!(
            endpoint.path(&["a/b?c", "é"]).unwrap().as_str(),
            "https://example.test/api/a%2Fb%3Fc/%C3%A9"
        );
        assert_eq!(
            endpoint.directory(&["issues"]).unwrap().as_str(),
            "https://example.test/api/issues/"
        );
        for segment in ["", ".", ".."] {
            assert_eq!(
                endpoint.path(&["issues", segment]),
                Err(CommandError::invalid(Field::Resource))
            );
        }
    }
}

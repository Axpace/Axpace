use reqwest::{Client, Method, Url, header, redirect::Policy};
use serde::{Deserialize, Serialize};
use std::{collections::HashMap, sync::Mutex, time::Duration};
use tauri::State;

const ORIGIN: &str = "https://axpace.app";
const MAX_BODY: usize = 11 * 1024 * 1024;
const MAX_RESPONSE: usize = 16 * 1024 * 1024;

pub struct Cloud(Mutex<Client>);

fn client() -> Client {
    let builder = Client::builder()
        .cookie_store(true)
        .redirect(Policy::none())
        .timeout(Duration::from_secs(60))
        .connect_timeout(Duration::from_secs(10));
    // Android has no platform-verifier JVM setup here; validate against bundled Mozilla roots.
    #[cfg(target_os = "android")]
    let builder =
        builder.tls_certs_only(webpki_root_certs::TLS_SERVER_ROOT_CERTS.iter().map(|cert| {
            reqwest::Certificate::from_der(cert.as_ref()).expect("Invalid bundled root certificate")
        }));
    builder
        .build()
        .expect("Unable to create the Axpace API client")
}

impl Default for Cloud {
    fn default() -> Self {
        // shortcut: cookies live only for this app run; use OS secure storage before persistent sign-in.
        Self(Mutex::new(client()))
    }
}

#[derive(Deserialize)]
pub struct ApiRequest {
    path: String,
    method: String,
    headers: HashMap<String, String>,
    body: Option<Vec<u8>>,
}

#[derive(Serialize)]
pub struct ApiResponse {
    status: u16,
    headers: HashMap<String, String>,
    body: Vec<u8>,
}

fn endpoint(path: &str) -> Result<Url, String> {
    if !path.starts_with('/')
        || path.starts_with("//")
        || path.len() > 8192
        || path.contains(['\\', '#', '\r', '\n'])
    {
        return Err("Invalid API path".into());
    }
    let url = Url::parse(&format!("{ORIGIN}/api/v1{path}")).map_err(|_| "Invalid API path")?;
    let encoded_path = url.path().to_ascii_lowercase();
    if url.origin().ascii_serialization() != ORIGIN
        || !url.path().starts_with("/api/v1/")
        || encoded_path.contains("%2f")
        || encoded_path.contains("%5c")
    {
        return Err("Only the Axpace API is allowed".into());
    }
    Ok(url)
}

fn build_request(client: &Client, request: ApiRequest) -> Result<reqwest::RequestBuilder, String> {
    let url = endpoint(&request.path)?;
    let method = match request.method.as_str() {
        "GET" => Method::GET,
        "POST" => Method::POST,
        "PUT" => Method::PUT,
        "PATCH" => Method::PATCH,
        "DELETE" => Method::DELETE,
        _ => return Err("Unsupported API method".into()),
    };
    if request
        .body
        .as_ref()
        .is_some_and(|body| body.len() > MAX_BODY)
    {
        return Err("Request exceeds the upload limit".into());
    }
    let mut headers = header::HeaderMap::new();
    for (name, value) in request.headers {
        let name = header::HeaderName::from_bytes(name.as_bytes()).map_err(|_| "Invalid header")?;
        if !matches!(name.as_str(), "authorization" | "content-type" | "accept") {
            return Err("Unsupported API header".into());
        }
        headers.insert(name, value.parse().map_err(|_| "Invalid header value")?);
    }
    // Email confirmation links use the public website, including when requested from the app.
    headers.insert(header::ORIGIN, header::HeaderValue::from_static(ORIGIN));
    let mut request_builder = client.request(method, url).headers(headers);
    if let Some(body) = request.body {
        request_builder = request_builder.body(body);
    }
    Ok(request_builder)
}

async fn execute(client: &Client, request: ApiRequest) -> Result<ApiResponse, String> {
    transfer(build_request(client, request)?).await
}

async fn transfer(request: reqwest::RequestBuilder) -> Result<ApiResponse, String> {
    let mut response = request
        .send()
        .await
        .map_err(|_| "Axpace에 연결하지 못했습니다. 인터넷 연결을 확인하세요.")?;
    if response.status().is_redirection() {
        return Err("API redirects are not allowed".into());
    }
    let status = response.status().as_u16();
    let headers = response
        .headers()
        .iter()
        .filter(|(name, _)| matches!(name.as_str(), "content-type" | "content-disposition"))
        .filter_map(|(name, value)| {
            value
                .to_str()
                .ok()
                .map(|value| (name.to_string(), value.to_owned()))
        })
        .collect();
    let mut body = Vec::new();
    while let Some(chunk) = response
        .chunk()
        .await
        .map_err(|_| "응답을 읽지 못했습니다.")?
    {
        if body.len() + chunk.len() > MAX_RESPONSE {
            return Err("API response is too large".into());
        }
        body.extend_from_slice(&chunk);
    }
    Ok(ApiResponse {
        status,
        headers,
        body,
    })
}

#[tauri::command]
pub async fn cloud_request(
    request: ApiRequest,
    cloud: State<'_, Cloud>,
) -> Result<ApiResponse, String> {
    let client = cloud
        .0
        .lock()
        .map_err(|_| "API session unavailable")?
        .clone();
    execute(&client, request).await
}

#[tauri::command]
pub fn clear_cloud_session(cloud: State<'_, Cloud>) -> Result<(), String> {
    *cloud.0.lock().map_err(|_| "API session unavailable")? = client();
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn refresh_cookie_stays_in_rust_and_redirects_are_rejected() {
        use std::{
            io::{BufRead, BufReader, Write},
            net::TcpListener,
        };
        let server = TcpListener::bind("127.0.0.1:0").unwrap();
        let url = format!("http://{}", server.local_addr().unwrap());
        let serving = std::thread::spawn(move || {
            for index in 0..3 {
                let (mut stream, _) = server.accept().unwrap();
                stream
                    .set_read_timeout(Some(Duration::from_secs(5)))
                    .unwrap();
                let mut reader = BufReader::new(stream.try_clone().unwrap());
                let mut request = String::new();
                loop {
                    let mut line = String::new();
                    reader.read_line(&mut line).unwrap();
                    if line == "\r\n" {
                        break;
                    }
                    assert!(!line.is_empty());
                    request.push_str(&line);
                }
                if index == 1 {
                    assert!(
                        request
                            .to_ascii_lowercase()
                            .contains("cookie: axpace_refresh=fixture")
                    );
                }
                let response = if index == 2 {
                    "HTTP/1.1 302 Found\r\nLocation: https://example.invalid\r\nContent-Length: 0\r\nConnection: close\r\n\r\n".to_owned()
                } else {
                    "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nSet-Cookie: axpace_refresh=fixture; HttpOnly; Path=/\r\nContent-Length: 2\r\nConnection: close\r\n\r\n{}".to_owned()
                };
                stream.write_all(response.as_bytes()).unwrap();
            }
        });
        tauri::async_runtime::block_on(async {
            let client = client();
            for _ in 0..2 {
                let response = transfer(client.get(&url)).await.unwrap();
                assert_eq!(response.body, b"{}");
                assert!(!response.headers.contains_key("set-cookie"));
            }
            assert!(
                matches!(transfer(client.get(&url)).await, Err(error) if error.contains("redirect"))
            );
        });
        serving.join().unwrap();
    }

    #[test]
    fn only_allows_api_paths_and_safe_request_headers() {
        for path in [
            "https://evil.example",
            "//evil.example",
            "/../../auth",
            "/%2e%2e/%2e%2e/",
            "/a%2fb",
            "/a\\b",
            "/health#x",
        ] {
            assert!(endpoint(path).is_err(), "{path}");
        }
        assert_eq!(
            endpoint("/orders?status=pending").unwrap().as_str(),
            "https://axpace.app/api/v1/orders?status=pending"
        );
        let client = client();
        for name in ["cookie", "host", "origin", "x-forwarded-for"] {
            assert!(
                build_request(
                    &client,
                    ApiRequest {
                        path: "/health".into(),
                        method: "GET".into(),
                        headers: HashMap::from([(name.into(), "x".into())]),
                        body: None
                    }
                )
                .is_err()
            );
        }
        assert!(
            build_request(
                &client,
                ApiRequest {
                    path: "/files".into(),
                    method: "POST".into(),
                    headers: HashMap::new(),
                    body: Some(vec![0; MAX_BODY + 1])
                }
            )
            .is_err()
        );
    }

    #[test]
    fn preserves_upload_body_and_authentication_headers() {
        let body = b"--boundary\r\nexample\r\n--boundary--".to_vec();
        let request = build_request(
            &client(),
            ApiRequest {
                path: "/files".into(),
                method: "POST".into(),
                headers: HashMap::from([
                    (
                        "content-type".into(),
                        "multipart/form-data; boundary=boundary".into(),
                    ),
                    ("authorization".into(), "Bearer test".into()),
                ]),
                body: Some(body.clone()),
            },
        )
        .unwrap()
        .build()
        .unwrap();
        assert_eq!(request.headers()["origin"], ORIGIN);
        assert_eq!(request.headers()["authorization"], "Bearer test");
        assert_eq!(request.body().unwrap().as_bytes().unwrap(), body);
    }

    #[test]
    #[ignore = "Read-only production health check, no account or mutations"]
    fn production_health() {
        let response = tauri::async_runtime::block_on(execute(
            &client(),
            ApiRequest {
                path: "/health".into(),
                method: "GET".into(),
                headers: HashMap::new(),
                body: None,
            },
        ))
        .unwrap();
        assert_eq!(response.status, 200);
        let body: serde_json::Value = serde_json::from_slice(&response.body).unwrap();
        assert_eq!(body["mode"], "supabase");
        assert_eq!(body["configured"], true);
        assert!(!response.headers.contains_key("set-cookie"));
    }
}

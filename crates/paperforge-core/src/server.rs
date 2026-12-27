//! Persistent stdio NDJSON server speaking PaperForge Protocol 0.1.0, matching
//! `internal/sdk/core_client.go` (`wireRequest` / `wireResponse`) 1:1.

use crate::hub::CoreHub;
use paperforge_sdk::{Event, RunOptions, RunResult, ToolCapability, ToolRequest};
use serde::{Deserialize, Serialize};
use std::collections::{BTreeMap, HashMap};
use std::error::Error;
use std::io::{self, BufRead, BufWriter, Write};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex};
use std::thread;

/// Single NDJSON request line sent to `paperforge-core serve --stdio`.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct WireRequest {
    #[serde(default)]
    pub id: String,
    #[serde(default)]
    pub method: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub request: Option<ToolRequest>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub job_id: Option<String>,
}

/// Single NDJSON response/event line emitted by `paperforge-core serve --stdio`.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct WireResponse {
    #[serde(rename = "type")]
    pub kind: String,
    pub id: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub ok: Option<bool>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub version: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub event: Option<Event>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub result: Option<RunResult>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub capabilities: Option<BTreeMap<String, ToolCapability>>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub error: Option<String>,
}

impl WireResponse {
    fn event(id: &str, event: Event) -> Self {
        Self {
            kind: "event".to_string(),
            id: id.to_string(),
            ok: None,
            version: None,
            event: Some(event),
            result: None,
            capabilities: None,
            error: None,
        }
    }

    fn ping(id: &str) -> Self {
        Self {
            kind: "result".to_string(),
            id: id.to_string(),
            ok: Some(true),
            version: Some(env!("CARGO_PKG_VERSION").to_string()),
            event: None,
            result: None,
            capabilities: None,
            error: None,
        }
    }

    fn capabilities(id: &str, capabilities: BTreeMap<String, ToolCapability>) -> Self {
        Self {
            kind: "result".to_string(),
            id: id.to_string(),
            ok: Some(true),
            version: None,
            event: None,
            result: None,
            capabilities: Some(capabilities),
            error: None,
        }
    }

    fn run_result(id: &str, result: RunResult) -> Self {
        Self {
            kind: "result".to_string(),
            id: id.to_string(),
            ok: Some(true),
            version: None,
            event: None,
            result: Some(result),
            capabilities: None,
            error: None,
        }
    }

    fn ok_ack(id: &str) -> Self {
        Self {
            kind: "result".to_string(),
            id: id.to_string(),
            ok: Some(true),
            version: None,
            event: None,
            result: None,
            capabilities: None,
            error: None,
        }
    }

    fn error(id: &str, message: impl Into<String>) -> Self {
        Self {
            kind: "result".to_string(),
            id: id.to_string(),
            ok: Some(false),
            version: None,
            event: None,
            result: None,
            capabilities: None,
            error: Some(message.into()),
        }
    }
}

type ActiveJobsMap = Arc<Mutex<HashMap<String, Arc<AtomicBool>>>>;

struct ActiveJobGuard {
    active_jobs: ActiveJobsMap,
    keys: Vec<String>,
}

impl Drop for ActiveJobGuard {
    fn drop(&mut self) {
        if let Ok(mut map) = self.active_jobs.lock() {
            for key in &self.keys {
                map.remove(key);
            }
        }
    }
}

/// Serves PaperForge Protocol 0.1.0 NDJSON requests over standard input/output.
///
/// Every outgoing line is valid compact JSON terminated by `\n` and flushed
/// immediately. Zero non-JSON diagnostics are ever written to stdout.
pub fn serve_stdio(hub: Arc<CoreHub>) -> Result<(), Box<dyn Error>> {
    let stdin = io::stdin();
    let stdout = io::stdout();
    let writer = Arc::new(Mutex::new(BufWriter::new(stdout)));
    serve_stream(hub, stdin.lock(), writer)
}

/// Generic NDJSON server loop over arbitrary buffered reader and synchronized writer.
///
/// Supports concurrent `run` requests and live `cancel` signaling while keeping
/// writer access serialized and flushing after every line.
pub fn serve_stream<R, W>(
    hub: Arc<CoreHub>,
    mut reader: R,
    writer: Arc<Mutex<W>>,
) -> Result<(), Box<dyn Error>>
where
    R: BufRead,
    W: Write + Send + 'static,
{
    let active_jobs: ActiveJobsMap = Arc::new(Mutex::new(HashMap::new()));
    let mut workers: Vec<thread::JoinHandle<()>> = Vec::new();
    let mut line = String::new();

    loop {
        line.clear();
        let bytes_read = reader.read_line(&mut line)?;
        if bytes_read == 0 {
            break;
        }
        let trimmed = line.trim();
        if trimmed.is_empty() {
            continue;
        }

        let wire_req: WireRequest = match serde_json::from_str(trimmed) {
            Ok(req) => req,
            Err(err) => {
                let _ = write_wire_line(
                    &writer,
                    &WireResponse::error("", format!("invalid request json: {err}")),
                );
                continue;
            }
        };

        let req_id = wire_req.id.clone();
        match wire_req.method.trim() {
            "ping" => {
                let _ = write_wire_line(&writer, &WireResponse::ping(&req_id));
            }
            "cancel" => {
                let target_job = wire_req
                    .job_id
                    .as_deref()
                    .map(str::trim)
                    .filter(|s| !s.is_empty())
                    .or_else(|| {
                        wire_req
                            .request
                            .as_ref()
                            .and_then(|r| r.job_id.as_deref())
                            .map(str::trim)
                            .filter(|s| !s.is_empty())
                    });
                if let Some(job_key) = target_job {
                    if let Ok(map) = active_jobs.lock() {
                        if let Some(flag) = map.get(job_key) {
                            flag.store(true, Ordering::SeqCst);
                        }
                    }
                }
                let _ = write_wire_line(&writer, &WireResponse::ok_ack(&req_id));
            }
            "capabilities" => {
                reap_finished(&mut workers);
                let hub_bg = Arc::clone(&hub);
                let writer_bg = Arc::clone(&writer);
                workers.push(thread::spawn(move || {
                    let caps = hub_bg.capabilities();
                    let _ = write_wire_line(&writer_bg, &WireResponse::capabilities(&req_id, caps));
                }));
            }
            "run" => {
                let Some(tool_req) = wire_req.request else {
                    let _ = write_wire_line(
                        &writer,
                        &WireResponse::error(&req_id, "method `run` requires `request`"),
                    );
                    continue;
                };

                reap_finished(&mut workers);

                // Register cancel flag synchronously before spawning so an immediate
                // follow-up `cancel` request on stdin never races worker startup.
                let cancel_flag = Arc::new(AtomicBool::new(false));
                let mut job_keys: Vec<String> = Vec::new();
                if let Some(jid) = tool_req
                    .job_id
                    .as_deref()
                    .map(str::trim)
                    .filter(|s| !s.is_empty())
                {
                    job_keys.push(jid.to_string());
                }
                if let Some(jid) = wire_req
                    .job_id
                    .as_deref()
                    .map(str::trim)
                    .filter(|s| !s.is_empty())
                {
                    if !job_keys.iter().any(|k| k == jid) {
                        job_keys.push(jid.to_string());
                    }
                }
                if !req_id.is_empty() && !job_keys.iter().any(|k| k == &req_id) {
                    job_keys.push(req_id.clone());
                }
                if let Ok(mut map) = active_jobs.lock() {
                    for key in &job_keys {
                        map.insert(key.clone(), Arc::clone(&cancel_flag));
                    }
                }

                let guard = ActiveJobGuard {
                    active_jobs: Arc::clone(&active_jobs),
                    keys: job_keys,
                };
                let hub_bg = Arc::clone(&hub);
                let writer_bg = Arc::clone(&writer);
                workers.push(thread::spawn(move || {
                    let _guard = guard;
                    let mut on_event = |ev: &Event| {
                        let _ =
                            write_wire_line(&writer_bg, &WireResponse::event(&req_id, ev.clone()));
                    };
                    let opts = RunOptions::new()
                        .cancel(cancel_flag)
                        .on_event(&mut on_event);
                    let result = hub_bg.run(&tool_req, opts);
                    let _ = write_wire_line(&writer_bg, &WireResponse::run_result(&req_id, result));
                }));
            }
            other => {
                let _ = write_wire_line(
                    &writer,
                    &WireResponse::error(&req_id, format!("unknown method `{other}`")),
                );
            }
        }
    }

    for handle in workers {
        let _ = handle.join();
    }
    Ok(())
}

fn reap_finished(handles: &mut Vec<thread::JoinHandle<()>>) {
    let mut i = 0;
    while i < handles.len() {
        if handles[i].is_finished() {
            let handle = handles.swap_remove(i);
            let _ = handle.join();
        } else {
            i += 1;
        }
    }
}

fn write_wire_line<W: Write>(writer: &Arc<Mutex<W>>, resp: &WireResponse) -> io::Result<()> {
    let encoded = serde_json::to_string(resp)
        .map_err(|err| io::Error::new(io::ErrorKind::InvalidData, err))?;
    let mut guard = writer
        .lock()
        .unwrap_or_else(|poisoned| poisoned.into_inner());
    guard.write_all(encoded.as_bytes())?;
    guard.write_all(b"\n")?;
    guard.flush()
}

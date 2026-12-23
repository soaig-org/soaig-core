use std::{
    fs,
    io::{self, Read, Write},
    os::unix::net::{UnixListener, UnixStream},
    path::Path,
    sync::{Arc, Condvar, Mutex},
    thread,
    time::Duration,
};

use crate::{Engine, Request, Settings, Verdict};

/// Holds the settings of the route, in JSON.
const SETTINGS_HEADER: &str = "Soaig-Settings";

/// Holds the path that the gateway made from the one of the client.
const PATH_HEADER: &str = "Soaig-Path";

/// The plugin sends at most 1 MiB of body, and nginx accepts less headers than that.
const MAX_MESSAGE: usize = 2 << 20;
const MAX_HEAD: usize = 512 << 10;
const MAX_HEADERS: usize = 32;

/// A log line has to stay readable, and the first rules are enough to understand.
const MAX_RULES: usize = 10;

/// Answers the plugin on a Unix socket. nginx keeps its connections open, and an
/// inspection only computes: a thread for each connection avoids any exchange between them.
pub fn serve(socket: &Path, rules: &Path) -> io::Result<()> {
    // The gateway may have killed the previous process, which then left its socket.
    match fs::remove_file(socket) {
        Err(error) if error.kind() != io::ErrorKind::NotFound => return Err(error),
        _ => {}
    }
    let listener = UnixListener::bind(socket)?;
    let shared =
        Arc::new(Shared { engine: Engine::new(rules), slots: Slots::new(thread::available_parallelism()?.get()) });
    eprintln!(r#"{{"level":"INFO","msg":"ready","component":"waf","engine":"zentinel-modsec"}}"#);
    for stream in listener.incoming() {
        let shared = shared.clone();
        let stream = stream?;
        // Without a thread, the connection is closed and the plugin applies on_failure.
        let _ = thread::Builder::new().spawn(move || shared.converse(stream));
    }
    Ok(())
}

struct Shared {
    engine: Engine,
    slots: Slots,
}

impl Shared {
    /// Answers the requests of a connection until it ends. An error of the socket only
    /// concerns the one who opened it.
    fn converse(&self, mut stream: UnixStream) {
        let mut buffer = Vec::with_capacity(8 << 10);
        while let Ok(Some(call)) = read_call(&mut stream, &mut buffer) {
            let last = call.is_err();
            let (status, body) =
                call.and_then(|call| self.answer(&call)).map_or_else(|failure| failure, |body| (200, body));
            if write_answer(&mut stream, status, &body).is_err() || last {
                return;
            }
        }
    }

    fn answer(&self, call: &Call) -> Result<String, Failure> {
        let settings: Settings =
            serde_json::from_slice(&call.settings).map_err(|error| (400, format!("read the settings: {error}")))?;
        let mut request = Request::parse(&call.message).map_err(|error| (400, error.to_owned()))?;
        request.path.clone_from(&call.path);
        // An inspection that starts later could end after the gateway gave up, and only
        // delay the ones that follow.
        let _slot = self
            .slots
            .enter(Duration::from_millis(settings.timeout) / 2)
            .ok_or((503, "too many requests to inspect".to_owned()))?;
        let mut verdict = self.engine.inspect(&request, &settings).map_err(|error| {
            eprintln!(
                "{}",
                serde_json::json!({"level": "ERROR", "msg": "inspection failed", "component": "waf", "error": error})
            );
            (500, error)
        })?;
        verdict.rules.truncate(MAX_RULES);
        Ok(write_verdict(&verdict))
    }
}

fn write_verdict(verdict: &Verdict) -> String {
    serde_json::to_string(verdict).expect("a verdict only holds texts and numbers")
}

/// A status and a message.
type Failure = (u16, String);

struct Call {
    settings: Vec<u8>,
    path: Vec<u8>,
    message: Vec<u8>,
}

/// Reads a request of HTTP/1.1 with a Content-Length, the only ones that the plugin sends.
/// It gives nothing at the end of the connection.
fn read_call(stream: &mut UnixStream, buffer: &mut Vec<u8>) -> io::Result<Option<Result<Call, Failure>>> {
    let refuse = |text: &str| Ok(Some(Err((400, text.to_owned()))));
    let head = loop {
        match read_head(buffer) {
            Ok(Some(head)) => break head,
            Ok(None) if buffer.len() > MAX_HEAD => return refuse("the headers are too large"),
            Ok(None) => {}
            Err(error) => return refuse(&error),
        }
        if fill(stream, buffer)? == 0 {
            return Ok(None);
        }
    };
    if head.length > MAX_MESSAGE {
        return refuse("read the request: it is too large");
    }
    let end = head.size + head.length;
    while buffer.len() < end {
        if fill(stream, buffer)? == 0 {
            return Ok(None);
        }
    }
    let message = buffer[head.size..end].to_vec();
    buffer.drain(..end);
    Ok(Some(Ok(Call { settings: head.settings, path: head.path, message })))
}

fn fill(stream: &mut UnixStream, buffer: &mut Vec<u8>) -> io::Result<usize> {
    let mut part = [0; 16 << 10];
    let count = stream.read(&mut part)?;
    buffer.extend_from_slice(&part[..count]);
    Ok(count)
}

struct Head {
    size: usize,
    length: usize,
    settings: Vec<u8>,
    path: Vec<u8>,
}

fn read_head(buffer: &[u8]) -> Result<Option<Head>, String> {
    let mut headers = [httparse::EMPTY_HEADER; MAX_HEADERS];
    let mut request = httparse::Request::new(&mut headers);
    let httparse::Status::Complete(size) = request.parse(buffer).map_err(|error| error.to_string())? else {
        return Ok(None);
    };
    let value = |name: &str| {
        request.headers.iter().find(|header| header.name.eq_ignore_ascii_case(name)).map(|header| header.value)
    };
    let length = value("Content-Length").and_then(|text| str::from_utf8(text).ok()?.parse().ok());
    Ok(Some(Head {
        size,
        length: length.ok_or("the request has no Content-Length")?,
        settings: value(SETTINGS_HEADER).unwrap_or_default().to_vec(),
        path: value(PATH_HEADER).unwrap_or_default().to_vec(),
    }))
}

fn write_answer(stream: &mut UnixStream, status: u16, body: &str) -> io::Result<()> {
    let kind = if status == 200 { "application/json" } else { "text/plain" };
    let answer = format!("HTTP/1.1 {status} -\r\nContent-Type: {kind}\r\nContent-Length: {}\r\n\r\n{body}", body.len());
    stream.write_all(answer.as_bytes())
}

/// Limits the inspections that run together: more of them than processors would all be
/// slower.
struct Slots {
    free: Mutex<usize>,
    released: Condvar,
}

struct Slot<'a>(&'a Slots);

impl Slots {
    fn new(count: usize) -> Self {
        Self { free: Mutex::new(count), released: Condvar::new() }
    }

    fn enter(&self, patience: Duration) -> Option<Slot<'_>> {
        let free = self.free.lock().unwrap();
        let (mut free, _) = self.released.wait_timeout_while(free, patience, |free| *free == 0).unwrap();
        *free = free.checked_sub(1)?;
        Some(Slot(self))
    }
}

impl Drop for Slot<'_> {
    fn drop(&mut self) {
        *self.0.free.lock().unwrap() += 1;
        self.0.released.notify_one();
    }
}

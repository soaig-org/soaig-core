use std::{
    collections::HashMap,
    fs,
    io::{self, Read, Write},
    os::{
        fd::OwnedFd,
        unix::net::{UnixListener, UnixStream},
    },
    panic::{AssertUnwindSafe, catch_unwind},
    path::Path,
    sync::{Arc, Mutex},
    thread,
    time::{Duration, SystemTime, UNIX_EPOCH},
};

use rustix::event::epoll::{self, CreateFlags, Event, EventData, EventFlags};

use crate::{Engine, Request, Settings, Verdict};

/// Holds the settings of the route, in JSON.
const SETTINGS_HEADER: &str = "Soaig-Settings";

/// Holds the path that the gateway made from the one of the client.
const PATH_HEADER: &str = "Soaig-Path";

/// Holds the address of the client.
const CLIENT_HEADER: &str = "Soaig-Client";

/// Holds the time when the gateway sent the request, in seconds.
const SENT_HEADER: &str = "Soaig-Sent";

/// The plugin sends at most 1 MiB of body, and nginx accepts less headers than that.
const MAX_MESSAGE: usize = 2 << 20;

/// The settings of the route are in the head, and 50 rules with many values take 600 KiB.
const MAX_HEAD: usize = 1 << 20;
const MAX_HEADERS: usize = 32;

/// A log line has to stay readable, and the first rules are enough to understand.
const MAX_RULES: usize = 10;

/// The plugin writes a message at once: only a gateway that stopped takes longer.
const MAX_PAUSE: Duration = Duration::from_secs(1);

/// Answers the plugin on a Unix socket. An inspection only computes: a thread for each
/// processor is enough, and a connection that waits only costs its socket.
pub fn serve(socket: &Path, rules: &Path) -> io::Result<()> {
    // The gateway may have killed the previous process, which then left its socket.
    match fs::remove_file(socket) {
        Err(error) if error.kind() != io::ErrorKind::NotFound => return Err(error),
        _ => {}
    }
    let listener = UnixListener::bind(socket)?;
    let shared = Arc::new(Shared { engine: Engine::new(rules), connections: Connections::new()? });
    for _ in 0..thread::available_parallelism()?.get() {
        let shared = shared.clone();
        thread::Builder::new().spawn(move || shared.inspect())?;
    }
    eprintln!(r#"{{"level":"INFO","msg":"ready","component":"waf","engine":"zentinel-modsec"}}"#);
    for (id, stream) in (0..).zip(listener.incoming()) {
        let stream = stream?;
        stream.set_read_timeout(Some(MAX_PAUSE))?;
        shared.connections.add(id, stream)?;
    }
    Ok(())
}

/// The connections that wait for a message. Each one belongs to a single thread while it
/// is out of here.
struct Connections {
    epoll: OwnedFd,
    waiting: Mutex<HashMap<u64, UnixStream>>,
}

impl Connections {
    fn new() -> io::Result<Self> {
        Ok(Self { epoll: epoll::create(CreateFlags::CLOEXEC)?, waiting: Mutex::default() })
    }

    /// Every thread waits here by itself: to hand a message over to another one would wake
    /// two of them for each request.
    fn next(&self) -> io::Result<(u64, UnixStream)> {
        loop {
            let mut events = [Event { flags: EventFlags::empty(), data: EventData::new_u64(0) }];
            match epoll::wait(&self.epoll, &mut events, None) {
                Err(rustix::io::Errno::INTR) => continue,
                result => result?,
            };
            let id = events[0].data.u64();
            if let Some(stream) = self.waiting.lock().unwrap().remove(&id) {
                return Ok((id, stream));
            }
        }
    }

    fn add(&self, id: u64, stream: UnixStream) -> io::Result<()> {
        // The other threads look for the stream as soon as epoll knows it.
        let mut waiting = self.waiting.lock().unwrap();
        epoll::add(&self.epoll, &stream, EventData::new_u64(id), EventFlags::IN | EventFlags::ONESHOT)?;
        waiting.insert(id, stream);
        Ok(())
    }

    fn give_back(&self, id: u64, stream: UnixStream) -> io::Result<()> {
        let mut waiting = self.waiting.lock().unwrap();
        epoll::modify(&self.epoll, &stream, EventData::new_u64(id), EventFlags::IN | EventFlags::ONESHOT)?;
        waiting.insert(id, stream);
        Ok(())
    }
}

struct Shared {
    engine: Engine,
    connections: Connections,
}

impl Shared {
    fn inspect(&self) {
        let mut buffer = Vec::new();
        while let Ok((id, mut stream)) = self.connections.next() {
            // An error only concerns the connection that made it, which closes.
            let goes_on = catch_unwind(AssertUnwindSafe(|| self.converse(&mut stream, &mut buffer)));
            if goes_on.unwrap_or(false) {
                let _ = self.connections.give_back(id, stream);
            }
        }
    }

    /// Answers the message that arrived, and tells whether others can follow.
    fn converse(&self, stream: &mut UnixStream, buffer: &mut Vec<u8>) -> bool {
        buffer.clear();
        loop {
            let Ok(Some(call)) = read_call(stream, buffer) else { return false };
            let last = call.is_err();
            let (status, body) =
                call.and_then(|call| self.answer(&call)).map_or_else(|failure| failure, |body| (200, body));
            if write_answer(stream, status, &body).is_err() || last {
                return false;
            }
            if buffer.is_empty() {
                return true;
            }
        }
    }

    fn answer(&self, call: &Call) -> Result<String, Failure> {
        let settings: Settings =
            serde_json::from_slice(&call.settings).map_err(|error| (400, format!("read the settings: {error}")))?;
        // An inspection that starts later could end after the gateway gave up, and only
        // delay the ones that follow.
        if call.waited() > Duration::from_millis(settings.timeout) / 2 {
            return Err((503, "too many requests to inspect".to_owned()));
        }
        let mut request = Request::parse(&call.message).map_err(|error| (400, error.to_owned()))?;
        request.path.clone_from(&call.path);
        request.client = String::from_utf8_lossy(&call.client).into_owned();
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
    client: Vec<u8>,
    sent: Option<Duration>,
    message: Vec<u8>,
}

impl Call {
    /// How long the message was in the socket, while every thread was busy.
    fn waited(&self) -> Duration {
        let now = SystemTime::now().duration_since(UNIX_EPOCH).unwrap_or_default();
        self.sent.map_or(Duration::ZERO, |sent| now.saturating_sub(sent))
    }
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
    Ok(Some(Ok(Call { settings: head.settings, path: head.path, client: head.client, sent: head.sent, message })))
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
    client: Vec<u8>,
    sent: Option<Duration>,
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
        client: value(CLIENT_HEADER).unwrap_or_default().to_vec(),
        sent: value(SENT_HEADER)
            .and_then(|text| Duration::try_from_secs_f64(str::from_utf8(text).ok()?.parse().ok()?).ok()),
    }))
}

fn write_answer(stream: &mut UnixStream, status: u16, body: &str) -> io::Result<()> {
    let kind = if status == 200 { "application/json" } else { "text/plain" };
    let answer = format!("HTTP/1.1 {status} -\r\nContent-Type: {kind}\r\nContent-Length: {}\r\n\r\n{body}", body.len());
    stream.write_all(answer.as_bytes())
}

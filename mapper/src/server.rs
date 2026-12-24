use std::{
    collections::HashMap,
    fs,
    io::{self, Read, Write},
    os::{
        fd::{AsFd, OwnedFd},
        unix::net::{UnixListener, UnixStream},
    },
    path::Path,
    process::{self, Command},
    rc::Rc,
    thread,
    time::{Duration, Instant},
};

use crate::{
    filter::{Failure, Filter, Mistake},
    watchdog::{Watchdog, forbid_core_dumps, now},
};

/// The plugin sends at most a filter of 64 KiB and a document of 1 MiB.
const MAX_MESSAGE: usize = 2 << 20;
const MAX_HEAD: usize = 8 << 10;
const MAX_HEADERS: usize = 16;

/// Filters that a process keeps compiled. Compiling takes about a millisecond.
const MAX_FILTERS: usize = 256;

/// nginx sends a request at once: a slow one is a mistake, which must not hold a process.
const PATIENCE: Duration = Duration::from_secs(1);

/// A process that dies sooner than this is not replaced at once, so that a filter that
/// always crashes does not take all the time of the machine.
const SHORT_LIFE: Duration = Duration::from_millis(50);

/// Keeps one process for each processor. They wait on the same socket, and each one
/// answers one request at a time: a filter that crashes only loses its own request.
/// `program` is this one, which runs again with "work" and the number of this process.
pub fn serve(program: &Path, socket: &Path) -> io::Result<()> {
    // The gateway may have killed the previous process, which then left its socket.
    match fs::remove_file(socket) {
        Err(error) if error.kind() != io::ErrorKind::NotFound => return Err(error),
        _ => {}
    }
    let listener = UnixListener::bind(socket)?;
    log("INFO", "ready");
    thread::scope(|scope| {
        for _ in 0..thread::available_parallelism()?.get() {
            scope.spawn(|| keep_alive(program, &listener));
        }
        Ok(())
    })
}

/// Starts a process again each time that it ends.
fn keep_alive(program: &Path, listener: &UnixListener) {
    let parent = process::id().to_string();
    loop {
        let started = Instant::now();
        let ended = listener
            .try_clone()
            .and_then(|listener| Command::new(program).args(["work", &parent]).stdin(OwnedFd::from(listener)).status());
        match ended {
            Ok(status) => log("WARN", &format!("a filter took too long or too much memory: {status}")),
            Err(error) => log("ERROR", &format!("cannot start a process: {error}")),
        }
        thread::sleep(SHORT_LIFE.saturating_sub(started.elapsed()));
    }
}

fn log(level: &str, message: &str) {
    eprintln!("{}", serde_json::json!({"level": level, "msg": message, "component": "mapper"}));
}

/// Answers the requests of the socket that the parent gives as the standard input.
/// `parent` is told by the parent itself, which may already be dead.
pub fn work(parent: u32) -> io::Result<()> {
    forbid_core_dumps()?;
    let listener = UnixListener::from(io::stdin().as_fd().try_clone_to_owned()?);
    let watchdog = Watchdog::start(parent);
    let mut filters = Filters::default();
    for stream in listener.incoming() {
        // An error of the socket only concerns the one who opened it.
        let _ = answer(stream?, &watchdog, &mut filters);
    }
    Ok(())
}

fn answer(mut stream: UnixStream, watchdog: &Watchdog, filters: &mut Filters) -> io::Result<()> {
    stream.set_read_timeout(Some(PATIENCE))?;
    stream.set_write_timeout(Some(PATIENCE))?;
    let Some(call) = Call::read(&mut stream)? else {
        return write_answer(&mut stream, 400, b"this is not a request of the plugin");
    };
    // The gateway gave up while the request waited for a process.
    if call.deadline <= now() {
        return Ok(());
    }
    let (status, body) = watchdog.limit(call.deadline, || match filters.get(call.filter()) {
        Ok(filter) => match filter.run(call.document()) {
            Ok(result) => (200, result),
            Err(Failure::Input(reason)) => (400, reason.into_bytes()),
            // The reason may hold a value of the document, which must not be in the logs.
            Err(Failure::Result(_)) => (422, b"the filter does not give one JSON document".to_vec()),
        },
        Err(Mistake { message, line, column }) => {
            (500, format!("line {line}, column {column}: {message}").into_bytes())
        }
    });
    write_answer(&mut stream, status, &body)
}

fn write_answer(stream: &mut UnixStream, status: u16, body: &[u8]) -> io::Result<()> {
    let kind = if status == 200 { "application/json" } else { "text/plain" };
    let head = format!(
        "HTTP/1.1 {status} -\r\nConnection: close\r\nContent-Type: {kind}\r\nContent-Length: {}\r\n\r\n",
        body.len()
    );
    stream.write_all(&[head.as_bytes(), body].concat())
}

/// The compiled filters, by their text.
#[derive(Default)]
struct Filters(HashMap<Vec<u8>, Rc<Filter>>);

impl Filters {
    fn get(&mut self, code: &[u8]) -> Result<Rc<Filter>, Mistake> {
        if let Some(filter) = self.0.get(code) {
            return Ok(filter.clone());
        }
        let filter = Rc::new(Filter::compile(&String::from_utf8_lossy(code))?);
        if self.0.len() >= MAX_FILTERS {
            self.0.clear();
        }
        self.0.insert(code.to_vec(), filter.clone());
        Ok(filter)
    }
}

/// A request of HTTP/1.1 whose body is the filter, then the document.
struct Call {
    body: Vec<u8>,
    filter_size: usize,
    /// When the gateway stops waiting, in milliseconds since 1970.
    deadline: u64,
}

impl Call {
    /// Gives nothing when the request is not one of the plugin.
    fn read(stream: &mut UnixStream) -> io::Result<Option<Self>> {
        let mut buffer = Vec::with_capacity(16 << 10);
        let head = loop {
            if fill(stream, &mut buffer)? == 0 {
                return Ok(None);
            }
            match Head::parse(&buffer) {
                Ok(Some(head)) => break head,
                Ok(None) if buffer.len() < MAX_HEAD => {}
                _ => return Ok(None),
            }
        };
        if head.length > MAX_MESSAGE || head.filter_size > head.length {
            return Ok(None);
        }
        let mut body = buffer.split_off(head.size);
        body.reserve(head.length.saturating_sub(body.len()));
        while body.len() < head.length {
            if fill(stream, &mut body)? == 0 {
                return Ok(None);
            }
        }
        body.truncate(head.length);
        Ok(Some(Self { body, filter_size: head.filter_size, deadline: head.deadline }))
    }

    fn filter(&self) -> &[u8] {
        &self.body[..self.filter_size]
    }

    fn document(&self) -> &[u8] {
        &self.body[self.filter_size..]
    }
}

fn fill(stream: &mut UnixStream, buffer: &mut Vec<u8>) -> io::Result<usize> {
    let mut part = [0; 64 << 10];
    let count = stream.read(&mut part)?;
    buffer.extend_from_slice(&part[..count]);
    Ok(count)
}

struct Head {
    size: usize,
    length: usize,
    filter_size: usize,
    deadline: u64,
}

impl Head {
    /// Gives nothing when the end is missing, and an error when the request is wrong.
    fn parse(buffer: &[u8]) -> Result<Option<Self>, ()> {
        let mut headers = [httparse::EMPTY_HEADER; MAX_HEADERS];
        let mut request = httparse::Request::new(&mut headers);
        let httparse::Status::Complete(size) = request.parse(buffer).map_err(|_| ())? else {
            return Ok(None);
        };
        let number = |name: &str| {
            let header = request.headers.iter().find(|header| header.name.eq_ignore_ascii_case(name));
            header.and_then(|header| str::from_utf8(header.value).ok()?.parse::<u64>().ok()).ok_or(())
        };
        Ok(Some(Self {
            size,
            length: number("Content-Length")? as usize,
            filter_size: number("Soaig-Filter-Size")? as usize,
            deadline: number("Soaig-Deadline")?,
        }))
    }
}

#[cfg(test)]
mod tests {
    use std::{
        io::{Read, Write},
        net::Shutdown,
        os::unix::{net::UnixStream, process::parent_id},
        path::Path,
    };

    use super::{Filters, MAX_FILTERS, answer, serve};
    use crate::watchdog::{Watchdog, now};

    /// Gives what the client reads, for a request that it ends or not.
    fn send(request: &str, ended: bool) -> String {
        let (mut client, server) = UnixStream::pair().unwrap();
        client.write_all(request.as_bytes()).unwrap();
        if ended {
            client.shutdown(Shutdown::Write).unwrap();
        }
        let _ = answer(server, &Watchdog::start(parent_id()), &mut Filters::default());
        let mut text = String::new();
        client.read_to_string(&mut text).unwrap();
        text
    }

    fn head(length: usize, filter_size: usize, deadline: u64) -> String {
        format!(
            "POST / HTTP/1.1\r\nContent-Length: {length}\r\nSoaig-Filter-Size: {filter_size}\r\nSoaig-Deadline: {deadline}\r\n\r\n"
        )
    }

    fn map(filter: &str, document: &str) -> String {
        send(&(head(filter.len() + document.len(), filter.len(), now() + 5000) + filter + document), false)
    }

    #[test]
    fn answers_as_http() {
        assert_eq!(
            map(".a", "{\"a\":\"é\"}"),
            "HTTP/1.1 200 -\r\nConnection: close\r\nContent-Type: application/json\r\nContent-Length: 4\r\n\r\n\"é\""
        );
    }

    #[test]
    fn says_what_is_wrong() {
        assert!(map(".", "{").starts_with("HTTP/1.1 400"));
        assert!(map(".a |", "{}").ends_with("line 1, column 5: expected term, found the end"));
        // The value of the document stays out of the answer, which the gateway logs.
        let answer = map("error(.)", "\"secret\"");
        assert!(answer.starts_with("HTTP/1.1 422") && !answer.contains("secret"), "{answer}");
    }

    #[test]
    fn refuses_what_the_plugin_does_not_send() {
        for request in [
            "hello\r\n\r\n".to_owned(),
            "GET / HTTP/1.1\r\n\r\n".to_owned(),
            "GET / HTTP/1.1\r\nContent-Length: a\r\n\r\n".to_owned(),
            format!("GET / HTTP/1.1\r\nA: {}", "a".repeat(9000)),
            head(1, 2, 1),
            head(3 << 20, 1, 1),
        ] {
            assert!(send(&request, false).starts_with("HTTP/1.1 400"), "{request}");
        }
    }

    #[test]
    fn does_not_wait_for_a_request_that_stops() {
        for request in ["GET / HTTP/1.1\r\n".to_owned(), head(9, 1, 1) + "."] {
            assert_eq!(send(&request, false), "");
            assert!(send(&request, true).starts_with("HTTP/1.1 400"));
        }
    }

    #[test]
    fn drops_a_request_that_came_too_late() {
        assert_eq!(send(&(head(2, 1, now()) + ".1"), false), "");
    }

    #[test]
    fn forgets_the_filters_when_there_are_too_many() {
        let mut filters = Filters::default();
        for number in 0..=MAX_FILTERS {
            let filter = filters.get(number.to_string().as_bytes()).unwrap();
            assert_eq!(filter.run(b"null").unwrap(), number.to_string().as_bytes());
        }
        assert_eq!(filters.0.len(), 1);
        assert!(filters.get(b"|").is_err());
    }

    #[test]
    fn needs_a_place_for_its_socket() {
        let directory = std::env::temp_dir();
        assert!(serve(Path::new("unused"), &directory).is_err());
        assert!(serve(Path::new("unused"), &directory.join("missing/socket")).is_err());
    }
}

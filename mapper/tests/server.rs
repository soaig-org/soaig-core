//! The command as the gateway runs it: a socket, and processes that a filter can crash.
use std::{
    io::{Read, Write},
    os::unix::{net::UnixStream, process::ExitStatusExt},
    path::{Path, PathBuf},
    process::{Command, Stdio},
    sync::LazyLock,
    thread,
    time::{Duration, Instant, SystemTime, UNIX_EPOCH},
};

const PROGRAM: &str = env!("CARGO_BIN_EXE_soaig-mapper");

/// One server for all the tests, on a socket that a dead process left there.
static SOCKET: LazyLock<PathBuf> = LazyLock::new(|| {
    let socket = std::env::temp_dir().join(format!("soaig-mapper-{}.sock", std::process::id()));
    std::fs::write(&socket, "").unwrap();
    let path = socket.clone();
    thread::spawn(move || soaig_mapper::serve(Path::new(PROGRAM), &path).unwrap());
    let started = Instant::now();
    while UnixStream::connect(&socket).is_err() {
        assert!(started.elapsed() < Duration::from_secs(5), "the server does not start");
        thread::sleep(Duration::from_millis(5));
    }
    socket
});

fn now() -> u64 {
    SystemTime::now().duration_since(UNIX_EPOCH).unwrap().as_millis() as u64
}

/// Gives the status and the body, or nothing when the process ended.
fn map(filter: &str, document: &str, time: u64) -> Option<(u16, String)> {
    let head = format!(
        "POST / HTTP/1.1\r\nHost: mapper\r\nContent-Length: {}\r\nSoaig-Filter-Size: {}\r\nSoaig-Deadline: {}\r\n\r\n",
        filter.len() + document.len(),
        filter.len(),
        now() + time
    );
    let mut stream = UnixStream::connect(&*SOCKET).unwrap();
    stream.write_all(&[head.as_bytes(), filter.as_bytes(), document.as_bytes()].concat()).unwrap();
    let mut answer = String::new();
    // A process that dies resets the connection: there is no answer then.
    let _ = stream.read_to_string(&mut answer);
    let (head, body) = answer.split_once("\r\n\r\n")?;
    assert!(head.contains(&format!("Content-Length: {}", body.len())), "{head}");
    Some((head.split(' ').nth(1)?.parse().ok()?, body.to_owned()))
}

#[test]
fn maps_documents() {
    let ok = |body: &str| Some((200, body.to_owned()));
    for _ in 0..20 {
        assert_eq!(map("{b: .a}", r#"{"a":"é"}"#, 5000), ok(r#"{"b":"é"}"#));
    }
    let long = format!("\"{}\"", "a".repeat(1 << 20));
    assert_eq!(map("length", &long, 5000), ok("1048576"));
    assert_eq!(map(".", &long, 5000), ok(&long));
}

#[test]
fn survives_every_filter() {
    let processes = thread::available_parallelism().unwrap().get();
    for filter in [
        "def f: f; f",
        "def f: 1 + f; f",
        "[range(infinite)]",
        "reduce range(infinite) as $i (\"a\"; . + .)",
        "last(range(infinite))",
        "reduce range(1000000) as $i (.; [.])",
    ] {
        thread::scope(|scope| {
            for _ in 0..processes {
                scope.spawn(|| assert!(map(filter, "1", 300).is_none(), "{filter}"));
            }
        });
        assert_eq!(map(".", "1", 5000), Some((200, "1".to_owned())), "after {filter}");
    }
}

/// The thread that stops a filter may still wait for the deadline of the one before.
#[test]
fn stops_a_filter_after_one_that_had_more_time() {
    let processes = thread::available_parallelism().unwrap().get();
    for _ in 0..processes * 4 {
        assert_eq!(map(".", "1", 60_000), Some((200, "1".to_owned())));
    }
    let started = Instant::now();
    thread::scope(|scope| {
        for _ in 0..processes {
            scope.spawn(|| assert!(map("def f: f; f", "1", 300).is_none()));
        }
    });
    assert!(started.elapsed() < Duration::from_secs(20), "it took {:?}", started.elapsed());
}

fn preview(request: &str) -> (bool, String) {
    let mut child = Command::new(PROGRAM).arg("preview").stdin(Stdio::piped()).stdout(Stdio::piped()).spawn().unwrap();
    child.stdin.take().unwrap().write_all(request.as_bytes()).unwrap();
    let output = child.wait_with_output().unwrap();
    (output.status.success(), String::from_utf8(output.stdout).unwrap())
}

#[test]
fn previews_a_filter() {
    for (request, answer) in [
        (r#"{"filter":".a","input":"{\"a\":[1]}"}"#, r#"{"output":"[\n  1\n]"}"#),
        (r#"{"filter":".a"}"#, "{}"),
        (
            r#"{"filter":".a |"}"#,
            r#"{"error":{"source":"filter","message":"expected term, found the end","line":1,"column":5}}"#,
        ),
        (
            r#"{"filter":"empty","input":"1"}"#,
            r#"{"error":{"source":"result","message":"the filter gives no result"}}"#,
        ),
    ] {
        assert_eq!(preview(request), (true, answer.to_owned()));
    }
    assert!(preview(r#"{"filter":".","input":"{"}"#).1.contains(r#""source":"input""#));
}

#[test]
fn stops_a_preview() {
    assert_eq!(preview(r#"{"filter":"last(range(infinite))","input":"1"}"#), (false, String::new()));
    assert!(!preview("hello").0);
}

/// The image of a process that crashes holds the document of a client. Writing it also
/// takes seconds, during which the process answers nobody.
#[test]
fn leaves_no_image_of_its_memory() {
    let mut child = Command::new("sh")
        .args(["-c", "ulimit -c $(ulimit -H -c); exec \"$0\" preview", PROGRAM])
        .current_dir(std::env::temp_dir())
        .stdin(Stdio::piped())
        .spawn()
        .unwrap();
    child.stdin.take().unwrap().write_all(br#"{"filter":"def f: 1 + f; f","input":"1"}"#).unwrap();
    let status = child.wait().unwrap();
    assert!(status.signal().is_some() && !status.core_dumped(), "{status}");
}

#[test]
fn explains_its_arguments() {
    assert_eq!(Command::new(PROGRAM).status().unwrap().code(), Some(2));
}

use std::{
    io::{Read, Write},
    os::unix::net::UnixStream,
    path::PathBuf,
    thread,
    time::{Duration, SystemTime, UNIX_EPOCH},
};

const SETTINGS: &str = r#"{"paranoia_level":4,"threshold":5,"timeout":10000}"#;
const ATTACK: &str = "GET /?a=<script>alert(1)</script>%27%20OR%201=1--;cat%20/etc/passwd HTTP/1.0\n\n";

fn start(name: &str) -> UnixStream {
    let socket = std::env::temp_dir().join(format!("soaig-waf-{name}-{}", std::process::id()));
    std::fs::write(&socket, "").unwrap();
    let path = socket.clone();
    thread::spawn(move || soaig_waf::serve(&path, &PathBuf::from(concat!(env!("CARGO_MANIFEST_DIR"), "/crs"))));
    (0..100)
        .find_map(|_| {
            UnixStream::connect(&socket).ok().or_else(|| {
                thread::sleep(Duration::from_millis(20));
                None
            })
        })
        .expect("the engine does not listen")
}

fn call(stream: &mut UnixStream, settings: &str, message: &str) -> (u16, String) {
    let sent = SystemTime::now().duration_since(UNIX_EPOCH).unwrap().as_secs_f64();
    let head = format!(
        "POST / HTTP/1.1\r\nHost: waf\r\nSoaig-Settings: {settings}\r\nSoaig-Path: /routed\r\nSoaig-Client: 192.0.2.7\r\nSoaig-Sent: {sent:.3}\r\nContent-Length: {}\r\n\r\n",
        message.len()
    );
    // In several parts, as a socket may give them.
    stream.write_all(&head.as_bytes()[..20]).unwrap();
    stream.write_all(&head.as_bytes()[20..]).unwrap();
    stream.write_all(message.as_bytes()).unwrap();
    let mut text = Vec::new();
    loop {
        let mut part = [0; 4096];
        let count = stream.read(&mut part).unwrap();
        text.extend_from_slice(&part[..count]);
        let answer = String::from_utf8_lossy(&text).into_owned();
        let Some((head, body)) = answer.split_once("\r\n\r\n") else { continue };
        let length: usize = head.rsplit(' ').next().unwrap().parse().unwrap();
        if body.len() == length {
            return (head[9..12].parse().unwrap(), body.to_owned());
        }
    }
}

#[test]
fn answers_several_requests_on_a_connection() {
    let mut stream = start("answers");
    let (status, body) = call(&mut stream, SETTINGS, ATTACK);
    assert_eq!(status, 200);
    let verdict: serde_json::Value = serde_json::from_str(&body).unwrap();
    assert_eq!(verdict["status"], 403);
    assert_eq!(verdict["rules"].as_array().unwrap().len(), 10, "{body}");
    let unknown = r#"{"timeout":2000,"exceptions":[{"rule":942100,"field":"NOTHING"}]}"#;
    for (settings, message, expected) in
        [("", ATTACK, 400), (SETTINGS, "GET", 400), (unknown, ATTACK, 500), (SETTINGS, ATTACK, 200)]
    {
        assert_eq!(call(&mut stream, settings, message).0, expected, "{settings} {message}");
    }
    // Refused on its headers, before the body comes.
    stream.write_all(b"POST / HTTP/1.1\r\nContent-Length: 2097153\r\n\r\n").unwrap();
    let mut answer = String::new();
    stream.read_to_string(&mut answer).unwrap();
    assert!(answer.starts_with("HTTP/1.1 400"), "{answer}");
}

#[test]
fn gives_what_the_gateway_knows_to_the_rules() {
    let settings = r#"{"paranoia_level":1,"threshold":5,"timeout":10000,"rules":[{"name":"path","field":"REQUEST_FILENAME","pattern":"^/routed$"},{"name":"client","conditions":[{"field":"CLIENT_IP","operator":"in_range","values":["192.0.2.7"]}]}]}"#;
    let (_, body) = call(&mut start("path"), settings, "GET /sent HTTP/1.1\nhost: a.test\n\n");
    assert!(body.contains(r#""name":"path""#) && body.contains(r#""name":"client""#), "{body}");
}

/// The first inspection compiles the rules, which takes longer than this timeout.
#[test]
fn refuses_to_start_too_late() {
    let socket = start("slots");
    let path = socket.peer_addr().unwrap().as_pathname().unwrap().to_owned();
    let count = 4 * thread::available_parallelism().unwrap().get();
    let answers: Vec<u16> = thread::scope(|scope| {
        let ask = || {
            let mut stream = UnixStream::connect(&path).unwrap();
            call(&mut stream, r#"{"paranoia_level":1,"threshold":5,"timeout":20}"#, ATTACK).0
        };
        let calls: Vec<_> = (0..count).map(|_| scope.spawn(ask)).collect();
        calls.into_iter().map(|call| call.join().unwrap()).collect()
    });
    assert!(answers.contains(&200) && answers.contains(&503), "{answers:?}");
}

#[test]
fn needs_a_socket() {
    let folder = std::env::temp_dir();
    // The first cannot be removed, the second cannot be opened.
    for socket in [folder.clone(), folder.join("soaig-missing/waf.sock")] {
        assert!(soaig_waf::serve(&socket, &folder).is_err(), "{socket:?}");
    }
}

/// Nothing that a connection sends stops the engine for the others.
#[test]
fn survives_what_it_cannot_read() {
    let mut stream = start("unreadable");
    let path = stream.peer_addr().unwrap().as_pathname().unwrap().to_owned();
    let endless = format!("POST / HTTP/1.1\r\nA: {}", "a".repeat(1200 << 10));
    for (text, answer) in [
        ("POST / HTTP/1.1\r\nContent-Length: 10\r\n\r\nabc", ""),
        ("POST / HTTP/1.1\r\n\r\n", "HTTP/1.1 400"),
        ("\0\r\n\r\n", "HTTP/1.1 400"),
        (&endless, "HTTP/1.1 400"),
    ] {
        let mut other = UnixStream::connect(&path).unwrap();
        // The engine may answer and close before it reads everything.
        let _ = other.write_all(text.as_bytes());
        let _ = other.shutdown(std::net::Shutdown::Write);
        let mut bytes = Vec::new();
        let _ = other.read_to_end(&mut bytes);
        assert!(String::from_utf8_lossy(&bytes).starts_with(answer), "{:.40}", text);
    }
    assert_eq!(call(&mut stream, SETTINGS, ATTACK).0, 200);
}

/// The threads of a test have its name, unless they choose another.
fn threads() -> usize {
    let name = std::fs::read("/proc/thread-self/comm").unwrap();
    let tasks = std::fs::read_dir("/proc/self/task").unwrap();
    tasks
        .filter(|task| std::fs::read(task.as_ref().unwrap().path().join("comm")).is_ok_and(|other| other == name))
        .count()
}

#[test]
fn shares_its_threads_between_the_connections() {
    let mut first = start("threads");
    let path = first.peer_addr().unwrap().as_pathname().unwrap().to_owned();
    call(&mut first, SETTINGS, ATTACK);
    let before = threads();
    let mut others: Vec<_> = (0..200).map(|_| UnixStream::connect(&path).unwrap()).collect();
    for _ in 0..2 {
        for stream in &mut others {
            assert_eq!(call(stream, SETTINGS, ATTACK).0, 200);
        }
    }
    assert_eq!(threads(), before);
}

use std::{
    io::{Read, Write},
    os::unix::net::UnixStream,
    path::PathBuf,
    thread,
    time::Duration,
};

const SETTINGS: &str = r#"{"paranoia_level":4,"threshold":5,"timeout":10000}"#;
const ATTACK: &str = "GET /?a=<script>alert(1)</script>%27%20OR%201=1--;cat%20/etc/passwd HTTP/1.0\n\n";

fn start(name: &str) -> UnixStream {
    let socket = std::env::temp_dir().join(format!("soaig-waf-{name}-{}", std::process::id()));
    std::fs::write(&socket, "").unwrap();
    let path = socket.clone();
    thread::spawn(move || soaig_waf_rust::serve(&path, &PathBuf::from(concat!(env!("CARGO_MANIFEST_DIR"), "/crs"))));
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
    let head = format!(
        "POST / HTTP/1.1\r\nHost: waf\r\nSoaig-Settings: {settings}\r\nContent-Length: {}\r\n\r\n",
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

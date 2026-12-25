/// What the client sent to the gateway, as bytes: the rules must see them as they came.
#[derive(Debug, Default, PartialEq)]
pub struct Request {
    pub method: Vec<u8>,
    pub target: Vec<u8>,
    /// The path that the gateway made from the target to choose the route.
    pub path: Vec<u8>,
    /// The address of the client, as the gateway knows it.
    pub client: String,
    pub protocol: Vec<u8>,
    pub headers: Vec<(Vec<u8>, Vec<u8>)>,
    pub body: Vec<u8>,
}

impl Request {
    /// Reads the text written by the plugin: the request line, a line for each header, an
    /// empty line, then the body. nginx already refused the names and the values that
    /// hold a line break.
    pub fn parse(text: &[u8]) -> Result<Self, &'static str> {
        let end = text.windows(2).position(|pair| pair == b"\n\n").ok_or("the headers have no end")?;
        let mut lines = text[..end].split(|byte| *byte == b'\n');
        let (method, rest) = cut(lines.next().unwrap_or_default(), b" ").unwrap_or_default();
        let space = rest.iter().rposition(|byte| *byte == b' ').ok_or("the request line is not complete")?;
        let headers = lines.map(|line| cut(line, b": ").unwrap_or((line, b"")));
        Ok(Self {
            method: method.to_vec(),
            target: rest[..space].to_vec(),
            protocol: rest[space + 1..].to_vec(),
            headers: headers.map(|(name, value)| (name.to_vec(), value.to_vec())).collect(),
            body: text[end + 2..].to_vec(),
            path: Vec::new(),
            client: String::new(),
        })
    }

    /// The media type of the body, in lower case and without its parameters.
    pub fn media_type(&self) -> String {
        let text = self.header("content-type").to_ascii_lowercase();
        text.split(';').next().unwrap_or_default().trim().to_owned()
    }

    /// The first value of a header, or an empty text.
    pub fn header(&self, name: &str) -> String {
        let header = self.headers.iter().find(|(other, _)| other.eq_ignore_ascii_case(name.as_bytes()));
        header.map(|(_, value)| String::from_utf8_lossy(value).into_owned()).unwrap_or_default()
    }
}

/// How the engine reads a body.
#[derive(Clone, Copy, Debug, PartialEq)]
pub enum Kind {
    Json,
    Xml,
    Multipart,
    Form,
}

impl Kind {
    /// The same choice as zentinel-modsec and the first rules of `rules.conf`.
    pub fn of(media_type: &str) -> Self {
        let application = media_type.strip_prefix("application/").unwrap_or_default();
        if media_type == "multipart/form-data" {
            Self::Multipart
        } else if media_type == "text/xml" || application.starts_with("xml") || media_type.ends_with("+xml") {
            Self::Xml
        } else if media_type == "text/json" || application.starts_with("json") || media_type.contains("+json") {
            Self::Json
        } else {
            Self::Form
        }
    }
}

fn cut<'a>(text: &'a [u8], separator: &[u8]) -> Option<(&'a [u8], &'a [u8])> {
    let at = text.windows(separator.len()).position(|part| part == separator)?;
    Some((&text[..at], &text[at + separator.len()..]))
}

#[cfg(test)]
mod tests {
    use super::Request;

    #[test]
    fn reads_the_message_of_the_plugin() {
        let request = Request::parse(b"POST /a b?c=d HTTP/1.1\nhost: a.test\nx: y: z\nempty: \n\nbody\n\nend").unwrap();
        assert_eq!(
            (&*request.method, &*request.target, &*request.protocol),
            (&b"POST"[..], &b"/a b?c=d"[..], &b"HTTP/1.1"[..])
        );
        let headers: [(&[u8], &[u8]); 3] = [(b"host", b"a.test"), (b"x", b"y: z"), (b"empty", b"")];
        assert!(request.headers.iter().map(|(name, value)| (&**name, &**value)).eq(headers));
        assert_eq!(request.body, b"body\n\nend");
    }

    #[test]
    fn refuses_what_is_not_a_request() {
        for text in ["", "GET / HTTP/1.1\nhost: a.test\n", "GET /\n\n", "\n\n"] {
            assert!(Request::parse(text.as_bytes()).is_err(), "{text:?}");
        }
    }

    #[test]
    fn media_type_has_no_parameter() {
        let request = Request::parse(b"POST / HTTP/1.1\nContent-Type: Text/XML; charset=utf-8\n\n").unwrap();
        assert_eq!(request.media_type(), "text/xml");
    }
}

use quick_xml::{Reader, events::Event};

use crate::request::{Kind, Request};

/// The rules look at each value, so a request with more of them is only read in part.
pub const MAX_VALUES: usize = 1000;

/// The part of a request that the rules read.
pub struct Readable<'a> {
    pub target: &'a [u8],
    pub body: &'a [u8],
    /// Whether something was left out.
    pub incomplete: bool,
}

/// Leaves out the values over the limit. zentinel-modsec has a limit of its own for JSON
/// and XML, and none for the other bodies: a megabyte of "a&a&a" would keep it busy.
pub fn readable(request: &Request) -> Readable<'_> {
    let kind = Kind::of(&request.media_type());
    let (body, body_cut) = match kind {
        Kind::Multipart if parts(&request.body) > MAX_VALUES => (&b""[..], true),
        Kind::Form => first_values(&request.body),
        _ => (&*request.body, false),
    };
    let (target, target_cut) = first_values(&request.target);
    // The engine takes a text without any element for an empty document.
    let body = if kind == Kind::Xml && !has_one_root(body) { b"<" } else { body };
    Readable { target, body, incomplete: body_cut || target_cut }
}

fn first_values(text: &[u8]) -> (&[u8], bool) {
    let last = text.iter().enumerate().filter(|(_, byte)| **byte == b'&').nth(MAX_VALUES - 1);
    last.map_or((text, false), |(end, _)| (&text[..end], true))
}

/// At least the number of parts of a multipart body: each one has this header.
fn parts(body: &[u8]) -> usize {
    const HEADER: &[u8] = b"content-disposition";
    body.windows(HEADER.len()).filter(|text| text.eq_ignore_ascii_case(HEADER)).count()
}

/// Tells whether a document is empty or has one root and no text around it. The other
/// errors are found by the engine.
fn has_one_root(body: &[u8]) -> bool {
    let mut reader = Reader::from_reader(body);
    reader.config_mut().expand_empty_elements = true;
    let (mut depth, mut roots) = (0usize, 0usize);
    loop {
        match reader.read_event() {
            Ok(Event::Start(_)) => {
                roots += usize::from(depth == 0);
                depth += 1;
            }
            Ok(Event::End(_)) => depth = depth.saturating_sub(1),
            Ok(Event::Text(text)) if depth == 0 && !text.iter().all(u8::is_ascii_whitespace) => return false,
            Ok(Event::CData(_) | Event::GeneralRef(_)) if depth == 0 => return false,
            Ok(Event::Eof) => return roots == 1 || body.iter().all(u8::is_ascii_whitespace),
            Ok(_) => {}
            Err(_) => return true,
        }
    }
}

#[cfg(test)]
mod tests {
    use super::{has_one_root, readable};
    use crate::Request;

    #[test]
    fn a_document_has_one_root() {
        for text in ["", " \n", "<a/>", "<?xml version=\"1.0\"?>\n<a><b/>text</a>\n", "<!-- c --><a/>"] {
            assert!(has_one_root(text.as_bytes()), "{text:?}");
        }
        for text in ["test", "<a/>text", "<a/><b/>", "&lt;a/>", "<?xml version=\"1.0\"?>"] {
            assert!(!has_one_root(text.as_bytes()), "{text:?}");
        }
    }

    #[test]
    fn a_document_can_have_another_encoding() {
        assert!(has_one_root(b"<a>caf\xe9</a>"));
        for text in [&b"caf\xe9"[..], b"<a/>caf\xe9", b"<a>caf\xe9</a><b/>"] {
            assert!(!has_one_root(text), "{text:?}");
        }
    }

    #[test]
    fn cuts_the_values_over_the_limit() {
        let form = |body: String| Request { target: b"/".into(), body: body.into_bytes(), ..Request::default() };
        assert!(!readable(&form(vec!["a"; 1000].join("&"))).incomplete);
        let request = form(vec!["a"; 1001].join("&"));
        let read = readable(&request);
        assert!(read.incomplete);
        assert_eq!(read.body.len(), 1999);
        let parts = "--x\r\nContent-Disposition: form-data; name=\"a\"\r\n\r\n1\r\n".repeat(1001);
        let mut request = form(parts);
        request.headers = vec![(b"content-type".into(), b"multipart/form-data; boundary=x".into())];
        assert!(readable(&request).incomplete);
    }
}

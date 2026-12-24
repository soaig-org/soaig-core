use std::{
    io::{self, Read, Write},
    os::unix::process::parent_id,
};

use serde::{Deserialize, Serialize};

use crate::{
    filter::{Failure, Filter, Mistake},
    watchdog::{Watchdog, forbid_core_dumps, now},
};

/// Time for one preview, in milliseconds. It is the longest that a gateway would wait.
const TIME: u64 = 1000;

#[derive(Deserialize)]
struct Request {
    filter: String,
    /// Without it, the filter is only checked.
    input: Option<String>,
}

#[derive(Serialize, Default)]
struct Answer {
    #[serde(skip_serializing_if = "Option::is_none")]
    output: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    error: Option<Problem>,
}

#[derive(Serialize)]
struct Problem {
    /// What to correct: "filter", "input" or "result".
    source: &'static str,
    #[serde(flatten)]
    mistake: Option<Mistake>,
    #[serde(skip_serializing_if = "Option::is_none", rename = "message")]
    reason: Option<String>,
}

/// Reads a filter and an example on the standard input, and writes the result or the
/// mistake. The control plane checks the filters with it.
pub fn preview() -> io::Result<()> {
    forbid_core_dumps()?;
    let mut text = String::new();
    io::stdin().read_to_string(&mut text)?;
    let request: Request = serde_json::from_str(&text)?;
    let answer = Watchdog::start(parent_id()).limit(now() + TIME, || answer(&request));
    io::stdout().write_all(&serde_json::to_vec(&answer)?)
}

fn answer(request: &Request) -> Answer {
    let filter = match Filter::compile(&request.filter) {
        Ok(filter) => filter,
        Err(mistake) => return Problem { source: "filter", mistake: Some(mistake), reason: None }.into(),
    };
    let Some(input) = &request.input else { return Answer::default() };
    match filter.run_pretty(input.as_bytes()) {
        Ok(output) => Answer { output: Some(output), error: None },
        Err(Failure::Input(reason)) => Problem { source: "input", mistake: None, reason: Some(reason) }.into(),
        Err(Failure::Result(reason)) => Problem { source: "result", mistake: None, reason: Some(reason) }.into(),
    }
}

impl From<Problem> for Answer {
    fn from(problem: Problem) -> Self {
        Self { output: None, error: Some(problem) }
    }
}

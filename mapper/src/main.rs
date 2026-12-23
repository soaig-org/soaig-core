//! Command soaig-mapper runs the filters that the plugin data-mapper gives it.
use std::{io, path::Path, process::ExitCode};

/// Enough for a document of 1 MiB and for what a filter makes of it. Above it, the
/// process stops and another one takes its place.
const MEMORY: usize = 256 << 20;

/// The same for an example, in the control plane, which has less memory than a gateway.
const PREVIEW_MEMORY: usize = 64 << 20;

#[global_allocator]
static ALLOCATOR: cap::Cap<mimalloc::MiMalloc> = cap::Cap::new(mimalloc::MiMalloc, MEMORY);

fn main() -> ExitCode {
    let arguments: Vec<String> = std::env::args().skip(1).collect();
    let result = match arguments.iter().map(String::as_str).collect::<Vec<_>>()[..] {
        ["serve", socket] => {
            std::env::current_exe().and_then(|program| soaig_mapper::serve(&program, Path::new(socket)))
        }
        ["work", parent] => soaig_mapper::work(parent.parse().unwrap_or_default()),
        ["preview"] => ALLOCATOR
            .set_limit(PREVIEW_MEMORY)
            .map_err(|_| io::ErrorKind::OutOfMemory.into())
            .and_then(|()| soaig_mapper::preview()),
        _ => {
            eprintln!("usage: soaig-mapper serve SOCKET | preview < REQUEST");
            return ExitCode::from(2);
        }
    };
    match result {
        Ok(()) => ExitCode::SUCCESS,
        Err(error) => {
            eprintln!("soaig-mapper: {error}");
            ExitCode::FAILURE
        }
    }
}

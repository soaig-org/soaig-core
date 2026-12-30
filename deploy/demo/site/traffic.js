// Asks the front door for random requests to the gateway. It runs in a worker, because
// browsers slow down the timers of a page that is behind another one, as this one is when
// the visitor looks at the portal.
const FIRST_REQUESTS = 15;
const PAUSE_AFTER_REFUSAL = 5000;
let sent = 0;

async function ask() {
  try {
    const response = await fetch("/traffic", { method: "POST" });
    if (!response.ok) return PAUSE_AFTER_REFUSAL;
  } catch {
    return PAUSE_AFTER_REFUSAL;
  }
  sent += 1;
  // Quick at first, so that the portal opens with something to show.
  return sent < FIRST_REQUESTS ? 100 : 300 + Math.random() * 700;
}

async function play() {
  setTimeout(play, await ask());
}
play();

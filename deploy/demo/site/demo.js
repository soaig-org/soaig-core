// Completes the page with the address of this demonstration, and opens the portal
// without its sign in page.
const portal = document.getElementById("portal");

for (const place of document.querySelectorAll("[data-origin]")) place.textContent = location.origin;

fetch("/visitor")
  .then((response) => response.json())
  .then(({ address }) => {
    document.getElementById("address").textContent = address;
  })
  .catch(() => {});

portal.addEventListener("click", async (event) => {
  event.preventDefault();
  try {
    const response = await fetch("/v1/session", { method: "POST" });
    // Where the portal keeps its session: src/api/session.tsx in soaig-portal.
    sessionStorage.setItem("soaig.token", (await response.json()).token);
  } finally {
    location.assign(portal.href);
  }
});

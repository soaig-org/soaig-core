// Completes the page with the address of this demonstration.
for (const place of document.querySelectorAll("[data-origin]")) place.textContent = location.origin;

fetch("/visitor")
  .then((response) => response.json())
  .then(({ address }) => {
    document.getElementById("address").textContent = address;
  })
  .catch(() => {});

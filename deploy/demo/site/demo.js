// Completes the page with the address of this demonstration.
for (const place of document.querySelectorAll("[data-origin]")) place.textContent = location.origin;

fetch("/visitor")
  .then((response) => response.json())
  .then(({ address }) => {
    document.getElementById("address").textContent = address;
  })
  .catch(() => {});

// Plays the clients of the bookshop, until this page is closed.
new Worker("/traffic.js");

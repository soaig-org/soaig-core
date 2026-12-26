// Opens the portal without its sign in page: every visitor is the same user, and the
// front door replaces this token.
// Where the portal keeps its session: src/api/session.tsx in soaig-portal.
if (!sessionStorage.getItem("soaig.token")) sessionStorage.setItem("soaig.token", "demo");

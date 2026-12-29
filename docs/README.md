# wg-m-core API

wg-m-core is a small private network for servers, laptops and phones, built on WireGuard. This API lets your own apps add and remove their devices, and decide which of them may talk to each other.

* **Address:** `http://10.99.0.1:8090`, or whatever the hub's address is. It is reachable only over the VPN, which also encrypts it.
* **Format:** JSON in and out.
* **Keys:** one or more per product. A product is anything you want to keep apart, such as one app. It sees only its own devices.

What the API cannot do, on purpose: manage keys or invites, pick addresses, open ports on the hub, or touch another product. That takes the `wg-m-core` command on the hub.

To install a hub first, see the [project page](https://github.com/kadi1m/wg-m-core#quick-start). The whole API is also in one file, [openapi.yaml](openapi.yaml), for making a client.

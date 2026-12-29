# Devices

A device is a laptop, a phone or a server on the network. `kind` is `device` for something a person uses and `node` for a server.

**Configs are shown once.** The hub does not keep private keys. If a config is lost, rotate the device to get a new one.

{% openapi src="https://raw.githubusercontent.com/kadi1m/wg-m-core/main/docs/openapi.yaml" path="/v1/devices" method="get" %}
[openapi.yaml](https://raw.githubusercontent.com/kadi1m/wg-m-core/main/docs/openapi.yaml)
{% endopenapi %}

{% openapi src="https://raw.githubusercontent.com/kadi1m/wg-m-core/main/docs/openapi.yaml" path="/v1/devices" method="post" %}
[openapi.yaml](https://raw.githubusercontent.com/kadi1m/wg-m-core/main/docs/openapi.yaml)
{% endopenapi %}

{% openapi src="https://raw.githubusercontent.com/kadi1m/wg-m-core/main/docs/openapi.yaml" path="/v1/devices/{id}" method="get" %}
[openapi.yaml](https://raw.githubusercontent.com/kadi1m/wg-m-core/main/docs/openapi.yaml)
{% endopenapi %}

{% openapi src="https://raw.githubusercontent.com/kadi1m/wg-m-core/main/docs/openapi.yaml" path="/v1/devices/{id}/rotate" method="post" %}
[openapi.yaml](https://raw.githubusercontent.com/kadi1m/wg-m-core/main/docs/openapi.yaml)
{% endopenapi %}

{% openapi src="https://raw.githubusercontent.com/kadi1m/wg-m-core/main/docs/openapi.yaml" path="/v1/devices/{id}" method="delete" %}
[openapi.yaml](https://raw.githubusercontent.com/kadi1m/wg-m-core/main/docs/openapi.yaml)
{% endopenapi %}

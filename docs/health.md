# Health and metrics

`/healthz` and `/readyz` need no key, but like everything here they answer only over the VPN.

{% openapi src="https://raw.githubusercontent.com/kadi1m/wg-m-core/main/docs/openapi.yaml" path="/healthz" method="get" %}
[openapi.yaml](https://raw.githubusercontent.com/kadi1m/wg-m-core/main/docs/openapi.yaml)
{% endopenapi %}

{% openapi src="https://raw.githubusercontent.com/kadi1m/wg-m-core/main/docs/openapi.yaml" path="/readyz" method="get" %}
[openapi.yaml](https://raw.githubusercontent.com/kadi1m/wg-m-core/main/docs/openapi.yaml)
{% endopenapi %}

{% openapi src="https://raw.githubusercontent.com/kadi1m/wg-m-core/main/docs/openapi.yaml" path="/metrics" method="get" %}
[openapi.yaml](https://raw.githubusercontent.com/kadi1m/wg-m-core/main/docs/openapi.yaml)
{% endopenapi %}

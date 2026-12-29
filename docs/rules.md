# Rules

Devices of a product cannot reach each other until a rule says so. A connection then needs two things:

1. a rule on the hub that lets one reach the other, which is what this page is about;
2. an open port on the machine at the other end, which only that machine decides.

A rule works in one direction: it lets `from` start connections to `to`, and the answers come back. Taking it away also cuts connections that are already open.

`all` stands for your whole product, including devices you add later. A rule to `all` leads to nodes only, never to a person's laptop or phone.

{% openapi src="https://raw.githubusercontent.com/kadi1m/wg-m-core/main/docs/openapi.yaml" path="/v1/rules" method="get" %}
[openapi.yaml](https://raw.githubusercontent.com/kadi1m/wg-m-core/main/docs/openapi.yaml)
{% endopenapi %}

{% openapi src="https://raw.githubusercontent.com/kadi1m/wg-m-core/main/docs/openapi.yaml" path="/v1/rules" method="post" %}
[openapi.yaml](https://raw.githubusercontent.com/kadi1m/wg-m-core/main/docs/openapi.yaml)
{% endopenapi %}

# Quickstart: Namespace-Scoped Metrics Proxy — Test Deployment

**Target audience**: Developers testing the proxy on a live OpenShift cluster.

---

## Prerequisites

- Access to an OpenShift cluster with the standard monitoring stack deployed
- Perses deployed and accessible
- `oc` CLI authenticated as a cluster admin
- The proxy container image built and pushed to a registry you control (see `make image-push`)

---

## Step 1: Create the namespace

```bash
export NS=<namespace>
oc create namespace "$NS" 2>/dev/null || true
```

---

## Step 2: Apply the base deployment

```bash
# Set your image location
export IMAGE=quay.io/<your-org>/prom-namespace-auth-proxy:latest

# Apply the base overlay
oc apply -k deploy/base/ -n "$NS"

# Patch the image (or edit deploy/base/deployment.yaml before applying)
oc set image deployment/prom-namespace-auth-proxy proxy=$IMAGE -n "$NS"

# Wait for the proxy to become ready
oc rollout status deployment/prom-namespace-auth-proxy -n "$NS"
```

**Expected output**: `deployment "prom-namespace-auth-proxy" successfully rolled out`

---

## Step 3: Expose the proxy via a Route

Create an OpenShift Route for external access:

```bash
oc create route reencrypt prom-namespace-auth-proxy \
  --service=prom-namespace-auth-proxy \
  --port=proxy \
  --insecure-policy=Redirect \
  -n "$NS"
```

Get the Route URL:

```bash
PROXY_HOST=$(oc get route prom-namespace-auth-proxy -n "$NS" -o jsonpath='{.spec.host}')
echo "Proxy URL: https://$PROXY_HOST"
```

---

## Step 4: Update the Perses datasource

If you are using the example `PersesDatasource` from `deploy/examples/persesdatasource.yaml`, you
must first populate the TLS Secret so that Perses can verify the proxy's serving certificate:

```bash
oc get configmap prom-namespace-auth-proxy-cabundle -n "$NS" \
  -o jsonpath='{.data.service-ca\.crt}' \
  | oc create secret generic namespace-auth-proxy-datasource-secret \
      -n "$NS" --from-file=service-ca.crt=/dev/stdin
```

Then apply the datasource (after updating the `<namespace>` placeholder in the URL):

```bash
oc apply -f deploy/examples/persesdatasource.yaml -n "$NS"
```

Alternatively, configure a Prometheus datasource in Perses manually with the proxy URL:

```
https://<PROXY_HOST>/
```

The datasource should use **Bearer Token** authentication set to the end-user's OpenShift token. In Perses, this is configured under **Datasource -> HTTP -> Headers** as:
```
Authorization: Bearer <token>
```

---

## Step 5: Validate with a direct test query

Use your own OpenShift token to test the proxy directly:

```bash
# Get your token
TOKEN=$(oc whoami -t)

# Test with a namespace-scoped instant query
curl -k -H "Authorization: Bearer $TOKEN" \
  "https://$PROXY_HOST/api/v1/query?query=up{namespace=\"<your-namespace>\"}&time=$(date +%s)"
```

**Expected result**: A JSON response with `"status": "success"` and metric data scoped to your namespace.

---

## Step 6: Verify rejection of unscoped queries

```bash
curl -k -H "Authorization: Bearer $TOKEN" \
  "https://$PROXY_HOST/api/v1/query?query=up&time=$(date +%s)"
```

**Expected result**: HTTP 400 with:
```json
{
  "status": "error",
  "errorType": "bad_data",
  "error": "query must contain at least one positive namespace label matcher"
}
```

---

## Step 7: Verify rejection of unauthorized namespaces

```bash
curl -k -H "Authorization: Bearer $TOKEN" \
  "https://$PROXY_HOST/api/v1/query?query=up{namespace=\"kube-system\"}&time=$(date +%s)"
```

**Expected result**: HTTP 403 (if your user does not have `view` access to `kube-system`):
```json
{
  "status": "error",
  "errorType": "forbidden",
  "error": "namespace \"kube-system\" is not authorized"
}
```

---

## Configuration Reference

The proxy is configured via CLI flags passed as container `args` in the Deployment. Edit `deploy/base/deployment.yaml` to add or override flags. See the [Configuration Reference](../README.md#configuration-reference) in the README for the full list of flags and defaults.

The only required flag is `-upstream`, which points at the Thanos tenancy endpoint. The typical value is:
```
-upstream=https://thanos-querier.openshift-monitoring.svc.cluster.local:9092
```

---

## Troubleshooting

**Proxy pod not starting**: Check `oc logs -n <namespace> deployment/prom-namespace-auth-proxy` for TLS configuration errors (missing cert files, wrong CA path).

**HTTP 400 — missing namespace matcher**: Your PromQL query does not include `{namespace="..."}`. All dashboard queries must have an explicit namespace matcher.

**HTTP 403 — empty intersection**: Your user token does not have `view` access to any of the namespaces referenced in the query. Run `oc auth can-i list pods -n <namespace>` to verify access.

**Metrics not appearing in Perses**: Check the datasource URL (must include scheme and host: `https://<PROXY_HOST>`) and that the `Authorization` header is being forwarded by Perses with the user's token.

**Checking proxy logs for rejection reasons**:
```bash
oc logs -n <namespace> -l app=prom-namespace-auth-proxy --tail=50
```
Each rejected request logs the outcome, reason, query namespaces, and authorized namespaces.

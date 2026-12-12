package client

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-log/tflog"
)

// NATOperation is the readback of an asynchronous NAT Gateway request.
type NATOperation struct {
	ID, Status                                         string
	Done                                               bool
	ErrorCode, ErrorMessage, CorrelationID, ResourceID string
	Revision                                           *int64
}

func natGatewayPath(gatewayID string) string {
	return "/v1/nat-gateways/" + url.PathEscape(gatewayID)
}

func (c *Client) GetNATOperation(ctx context.Context, gatewayID, opID string) (*NATOperation, error) {
	status, body, err := c.do(ctx, http.MethodGet, natGatewayPath(gatewayID)+"/operations/"+url.PathEscape(opID), nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, apiError(status, body)
	}
	op, err := decodeNATOperation(body)
	if err != nil {
		return nil, err
	}
	if op.ID != opID {
		return nil, errors.New("NAT operation response has a different ID")
	}
	return op, nil
}

func decodeNATOperation(body []byte) (*NATOperation, error) {
	var wire struct {
		ID            string `json:"id"`
		Done          *bool  `json:"done"`
		CorrelationID string `json:"correlation_id"`
		Metadata      struct {
			Status string `json:"status"`
		} `json:"metadata"`
		Response struct {
			ID       string `json:"id"`
			Revision *int64 `json:"revision"`
		} `json:"response"`
		Error struct {
			Code          string `json:"code"`
			Message       string `json:"message"`
			CorrelationID string `json:"correlation_id"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		return nil, fmt.Errorf("decoding NAT operation: %w", err)
	}
	if wire.ID == "" || wire.Done == nil || wire.Metadata.Status == "" {
		return nil, errors.New("NAT operation response is missing required fields")
	}
	correlationID := wire.CorrelationID
	if correlationID == "" {
		correlationID = wire.Error.CorrelationID
	}
	return &NATOperation{
		ID: wire.ID, Status: wire.Metadata.Status, Done: *wire.Done,
		ErrorCode: wire.Error.Code, ErrorMessage: wire.Error.Message, CorrelationID: correlationID,
		ResourceID: wire.Response.ID, Revision: wire.Response.Revision,
	}, nil
}

var natLogCodePattern = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,79}$`)

// NATErrorCode maps an API error code to the log collector's format.
func NATErrorCode(err error, fallback string) string {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		if code := strings.ToLower(apiErr.Code); natLogCodePattern.MatchString(code) {
			return code
		}
	}
	return fallback
}

// LogNATEvent writes through Terraform's provider logger. Tenant and deployment
// environment are not exposed by the customer API to the provider.
func LogNATEvent(ctx context.Context, phase, result, code, correlationID, message string) {
	fields := map[string]any{"phase": phase, "result": result, "error_code": code}
	if correlationID != "" {
		fields["correlation_id"] = correlationID
	}
	if result == "failed" {
		tflog.Error(ctx, message, fields)
	} else {
		tflog.Warn(ctx, message, fields)
	}
}

// NewNATIdempotencyKey returns a random UUID v4 for one logical mutation.
func NewNATIdempotencyKey() string {
	var id [16]byte
	rand.Read(id[:])
	id[6] = id[6]&0x0f | 0x40
	id[8] = id[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
}

func natOptions(clusterUUID, key string) RequestOptions {
	options := RequestOptions{IdempotencyKey: key}
	if clusterUUID != "" {
		options.Query = url.Values{"cluster_uuid": {clusterUUID}}
	}
	return options
}

func (c *Client) listNATRules(ctx context.Context, path, clusterUUID string) ([]byte, error) {
	status, body, _, err := c.doWith(ctx, http.MethodGet, path, natOptions(clusterUUID, ""), nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, apiError(status, body)
	}
	return body, nil
}

func (c *Client) deleteNATRule(ctx context.Context, path, clusterUUID string) error {
	status, body, _, err := c.doWith(ctx, http.MethodDelete, path, natOptions(clusterUUID, NewNATIdempotencyKey()), nil)
	if err != nil {
		return err
	}
	if status != http.StatusNoContent && status != http.StatusNotFound {
		return apiError(status, body)
	}
	return nil
}

type IPsecTunnelInput struct {
	Name           string          `json:"name"`
	Description    *string         `json:"description"`
	RemotePeerIP   string          `json:"remote_peer_ip"`
	RemoteSubnets  []string        `json:"remote_subnets"`
	LocalSubnets   []string        `json:"local_subnets"`
	RemotePeerID   *string         `json:"remote_peer_id"`
	LocalID        *string         `json:"local_id"`
	IKEVersion     int64           `json:"ike_version"`
	AuthMethod     string          `json:"auth_method"`
	Phase1Settings json.RawMessage `json:"phase1_settings"`
	Phase2Settings json.RawMessage `json:"phase2_settings"`
	Enabled        bool            `json:"enabled"`
}

type IPsecTunnel struct {
	IPsecTunnelInput
	NATOwnership
	ID               string  `json:"id"`
	ClusterBindingID *string `json:"cluster_binding_id"`
	PSKConfigured    bool    `json:"psk_configured"`
	Status           string  `json:"status"`
	LastHandshakeAt  *string `json:"last_handshake_at"`
}

func (c *Client) CreateIPsecTunnel(ctx context.Context, gatewayID, clusterUUID string, input IPsecTunnelInput, psk *string, key string) (*IPsecTunnel, error) {
	payload := struct {
		IPsecTunnelInput
		PSK *string `json:"psk,omitempty"`
	}{IPsecTunnelInput: input, PSK: psk}
	status, body, _, err := c.doWith(ctx, http.MethodPost, natGatewayPath(gatewayID)+"/ipsec-tunnels", natOptions(clusterUUID, key), payload)
	if err != nil {
		return nil, err
	}
	if status != http.StatusCreated {
		apiErr := apiError(status, body)
		// A validation response can include request values. Keep only the API metadata.
		return nil, &APIError{StatusCode: status, Code: apiErr.Code, CorrelationID: apiErr.CorrelationID}
	}
	var tunnel IPsecTunnel
	if err := json.Unmarshal(body, &tunnel); err != nil {
		return nil, errors.New("invalid IPsec tunnel response")
	}
	return &tunnel, nil
}

func (c *Client) ListIPsecTunnelsRaw(ctx context.Context, gatewayID, clusterUUID string) ([]byte, error) {
	return c.listNATRules(ctx, natGatewayPath(gatewayID)+"/ipsec-tunnels", clusterUUID)
}

func (c *Client) DeleteIPsecTunnel(ctx context.Context, gatewayID, clusterUUID, id string) error {
	return c.deleteNATRule(ctx, natGatewayPath(gatewayID)+"/ipsec-tunnels/"+url.PathEscape(id), clusterUUID)
}

type ConnectionRuleInput struct {
	Direction            string  `json:"direction" tfsdk:"direction"`
	SourceBindingID      string  `json:"source_binding_id" tfsdk:"source_binding_id"`
	DestinationBindingID string  `json:"destination_binding_id" tfsdk:"destination_binding_id"`
	SourceCIDR           string  `json:"source_cidr" tfsdk:"source_cidr"`
	DestinationCIDR      string  `json:"destination_cidr" tfsdk:"destination_cidr"`
	Protocol             string  `json:"protocol" tfsdk:"protocol"`
	DestinationPortStart *int64  `json:"destination_port_start" tfsdk:"destination_port_start"`
	DestinationPortEnd   *int64  `json:"destination_port_end" tfsdk:"destination_port_end"`
	Priority             int64   `json:"priority" tfsdk:"priority"`
	Description          *string `json:"description" tfsdk:"description"`
}

type ConnectionRule struct {
	ConnectionRuleInput
	NATOwnership
	RuleID       string `json:"rule_id"`
	ConnectionID string `json:"connection_id"`
	Action       string `json:"action"`
	Enabled      *bool  `json:"enabled"`
}

type Connection struct {
	ID              string  `json:"connection_id"`
	Status          string  `json:"status"`
	DesiredRevision int64   `json:"desired_revision"`
	ActiveRevision  *int64  `json:"active_revision"`
	LastErrorCode   *string `json:"last_error_code"`
}

func natConnectionPath(gatewayID, connectionID string) string {
	return natGatewayPath(gatewayID) + "/connections/" + url.PathEscape(connectionID)
}

func (c *Client) ListConnectionRules(ctx context.Context, gatewayID, connectionID string) ([]byte, string, error) {
	status, body, headers, err := c.doWith(ctx, http.MethodGet, natConnectionPath(gatewayID, connectionID)+"/rules", RequestOptions{}, nil)
	if err != nil {
		return nil, "", err
	}
	if status != http.StatusOK {
		return nil, "", apiError(status, body)
	}
	return body, headers.Get("ETag"), nil
}

func (c *Client) GetConnection(ctx context.Context, gatewayID, connectionID string) (*Connection, error) {
	var out Connection
	if err := c.getNATInventory(ctx, natConnectionPath(gatewayID, connectionID), "", &out); err != nil {
		return nil, err
	}
	if out.ID != connectionID || out.Status == "" || out.DesiredRevision < 1 ||
		out.ActiveRevision == nil || *out.ActiveRevision < 0 || *out.ActiveRevision > out.DesiredRevision {
		return nil, errors.New("connection response has an invalid identity, status, or revision")
	}
	return &out, nil
}

func (c *Client) CreateConnectionRule(ctx context.Context, gatewayID, connectionID string, input ConnectionRuleInput, ifMatch, key string) (*ConnectionRule, error) {
	return c.writeConnectionRule(ctx, http.MethodPost, natConnectionPath(gatewayID, connectionID)+"/rules", http.StatusCreated, input, ifMatch, key)
}

func (c *Client) UpdateConnectionRule(ctx context.Context, gatewayID, connectionID, ruleID string, input ConnectionRuleInput, ifMatch, key string) (*ConnectionRule, error) {
	return c.writeConnectionRule(ctx, http.MethodPatch, natConnectionPath(gatewayID, connectionID)+"/rules/"+url.PathEscape(ruleID), http.StatusOK, input, ifMatch, key)
}

func (c *Client) writeConnectionRule(ctx context.Context, method, path string, wantStatus int, input ConnectionRuleInput, ifMatch, key string) (*ConnectionRule, error) {
	status, body, _, err := c.doWith(ctx, method, path, RequestOptions{IfMatch: ifMatch, IdempotencyKey: key}, input)
	if err != nil {
		return nil, err
	}
	if status != wantStatus {
		return nil, apiError(status, body)
	}
	var rule ConnectionRule
	if err := json.Unmarshal(body, &rule); err != nil {
		return nil, fmt.Errorf("decoding the connection rule: %w", err)
	}
	return &rule, nil
}

func (c *Client) DeleteConnectionRule(ctx context.Context, gatewayID, connectionID, ruleID, ifMatch, key string) error {
	path := natConnectionPath(gatewayID, connectionID) + "/rules/" + url.PathEscape(ruleID)
	status, body, _, err := c.doWith(ctx, http.MethodDelete, path, RequestOptions{IfMatch: ifMatch, IdempotencyKey: key}, nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return apiError(status, body)
	}
	return nil
}

type SNATRuleInput struct {
	InternalCIDR     string  `json:"internal_cidr"`
	OutboundPublicIP string  `json:"outbound_public_ip"`
	Description      *string `json:"description"`
}

type SNATRule struct {
	SNATRuleInput
	NATOwnership
	ID               string  `json:"id"`
	ClusterBindingID *string `json:"cluster_binding_id"`
}

func (c *Client) CreateSNATRule(ctx context.Context, gatewayID, clusterUUID string, in SNATRuleInput, key string) (*SNATRule, error) {
	status, body, _, err := c.doWith(ctx, http.MethodPost, natGatewayPath(gatewayID)+"/snat-rules", natOptions(clusterUUID, key), in)
	if err != nil {
		return nil, err
	}
	if status != http.StatusCreated {
		return nil, apiError(status, body)
	}
	var rule SNATRule
	if err := json.Unmarshal(body, &rule); err != nil {
		return nil, fmt.Errorf("decoding SNAT rule: %w", err)
	}
	return &rule, nil
}

func (c *Client) ListSNATRulesRaw(ctx context.Context, gatewayID, clusterUUID string) ([]byte, error) {
	return c.listNATRules(ctx, natGatewayPath(gatewayID)+"/snat-rules", clusterUUID)
}

func (c *Client) DeleteSNATRule(ctx context.Context, gatewayID, clusterUUID, id string) error {
	return c.deleteNATRule(ctx, natGatewayPath(gatewayID)+"/snat-rules/"+url.PathEscape(id), clusterUUID)
}

type StaticRouteInput struct {
	Subnet      string  `json:"subnet"`
	NextHop     string  `json:"next_hop"`
	Description *string `json:"description"`
}

type StaticRoute struct {
	StaticRouteInput
	NATOwnership
	ID               string  `json:"id"`
	ClusterBindingID *string `json:"cluster_binding_id"`
}

func (c *Client) CreateStaticRoute(ctx context.Context, gatewayID, clusterUUID string, in StaticRouteInput, key string) (*StaticRoute, error) {
	status, body, _, err := c.doWith(ctx, http.MethodPost, natGatewayPath(gatewayID)+"/static-routes", natOptions(clusterUUID, key), in)
	if err != nil {
		return nil, err
	}
	if status != http.StatusCreated {
		return nil, apiError(status, body)
	}
	var route StaticRoute
	if err := json.Unmarshal(body, &route); err != nil {
		return nil, fmt.Errorf("decoding static route: %w", err)
	}
	return &route, nil
}

func (c *Client) ListStaticRoutesRaw(ctx context.Context, gatewayID, clusterUUID string) ([]byte, error) {
	return c.listNATRules(ctx, natGatewayPath(gatewayID)+"/static-routes", clusterUUID)
}

func (c *Client) DeleteStaticRoute(ctx context.Context, gatewayID, clusterUUID, id string) error {
	return c.deleteNATRule(ctx, natGatewayPath(gatewayID)+"/static-routes/"+url.PathEscape(id), clusterUUID)
}

type EgressRuleInput struct {
	Mode                 string  `json:"mode"`
	SourceCIDR           *string `json:"source_cidr"`
	SourcePortRange      *string `json:"source_port_range"`
	DestinationCIDR      *string `json:"destination_cidr,omitempty"`
	DestinationPortRange *string `json:"destination_port_range"`
	CIDROrDomain         *string `json:"cidr_or_domain"`
	PortRange            *string `json:"port_range"`
	Protocol             string  `json:"protocol"`
	ScopeClusterID       *string `json:"scope_cluster_id"`
	Priority             int64   `json:"priority"`
	Description          *string `json:"description"`
}

type EgressRule struct {
	EgressRuleInput
	NATOwnership
	ID string `json:"id"`
}

func (c *Client) CreateEgressRule(ctx context.Context, gatewayID, clusterUUID string, in EgressRuleInput, key string) (*EgressRule, int, error) {
	status, body, _, err := c.doWith(ctx, http.MethodPost, natGatewayPath(gatewayID)+"/egress-rules", natOptions(clusterUUID, key), in)
	if err != nil {
		return nil, status, err
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return nil, status, apiError(status, body)
	}
	var rule EgressRule
	if err := json.Unmarshal(body, &rule); err != nil {
		return nil, status, fmt.Errorf("decoding egress rule: %w", err)
	}
	return &rule, status, nil
}

func (c *Client) ListEgressRulesRaw(ctx context.Context, gatewayID, clusterUUID string) ([]byte, error) {
	return c.listNATRules(ctx, natGatewayPath(gatewayID)+"/egress-rules", clusterUUID)
}

func (c *Client) UpdateEgressRule(ctx context.Context, gatewayID, clusterUUID, id string, in EgressRuleInput, key string) (*EgressRule, error) {
	status, body, _, err := c.doWith(ctx, http.MethodPatch, natGatewayPath(gatewayID)+"/egress-rules/"+url.PathEscape(id), natOptions(clusterUUID, key), in)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, apiError(status, body)
	}
	var rule EgressRule
	if err := json.Unmarshal(body, &rule); err != nil {
		return nil, fmt.Errorf("decoding egress rule: %w", err)
	}
	return &rule, nil
}

func (c *Client) DeleteEgressRule(ctx context.Context, gatewayID, clusterUUID, id string) error {
	return c.deleteNATRule(ctx, natGatewayPath(gatewayID)+"/egress-rules/"+url.PathEscape(id), clusterUUID)
}

type EgressDefault struct {
	Mode string `json:"mode"`
}

func (c *Client) GetEgressDefault(ctx context.Context, gatewayID string) (*EgressDefault, error) {
	return c.egressDefault(ctx, http.MethodGet, gatewayID, "", nil)
}

func (c *Client) PutEgressDefault(ctx context.Context, gatewayID, mode, key string) (*EgressDefault, error) {
	return c.egressDefault(ctx, http.MethodPut, gatewayID, key, EgressDefault{Mode: mode})
}

func (c *Client) egressDefault(ctx context.Context, method, gatewayID, key string, payload any) (*EgressDefault, error) {
	status, body, _, err := c.doWith(ctx, method, natGatewayPath(gatewayID)+"/egress-default", RequestOptions{IdempotencyKey: key}, payload)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, apiError(status, body)
	}
	var configured EgressDefault
	if err := json.Unmarshal(body, &configured); err != nil {
		return nil, fmt.Errorf("decoding egress default: %w", err)
	}
	if configured.Mode != "allow" && configured.Mode != "deny" {
		return nil, errors.New("egress default response has an invalid mode")
	}
	return &configured, nil
}

type IngressDefault struct {
	Mode            string `json:"mode"`
	DesiredStatus   string `json:"desired_status"`
	DesiredRevision *int64 `json:"desired_revision"`
	ActiveRevision  *int64 `json:"active_revision"`
}

func (c *Client) GetIngressDefault(ctx context.Context, gatewayID, clusterUUID string) (*IngressDefault, error) {
	var out IngressDefault
	if err := c.getNATInventory(ctx, natGatewayPath(gatewayID)+"/ingress-default", clusterUUID, &out); err != nil {
		return nil, err
	}
	if (out.Mode != "allow" && out.Mode != "deny") || out.DesiredStatus == "" {
		return nil, errors.New("ingress default response has an invalid mode or status")
	}
	return &out, nil
}

func (c *Client) PutIngressDefault(ctx context.Context, gatewayID, clusterUUID, mode, key string) (*NATOperation, error) {
	payload := map[string]string{"mode": mode}
	status, body, _, err := c.doWith(ctx, http.MethodPut,
		natGatewayPath(gatewayID)+"/ingress-default", natOptions(clusterUUID, key), payload)
	if err != nil {
		return nil, err
	}
	if status != http.StatusAccepted {
		return nil, apiError(status, body)
	}
	return decodeNATOperation(body)
}

// Package routing evaluates routes against caller-supplied inventory and evidence.
package routing

import (
	"github.com/easel/fizeau/internal/endpoint"
	"github.com/easel/fizeau/internal/execmodel"
	"github.com/easel/fizeau/internal/routing"
)

type RouteRequest = routing.Request
type RoutingSnapshot = routing.Inputs
type RouteDecision = routing.Decision
type RouteCandidate = routing.Candidate
type TargetDescriptor = routing.HarnessEntry
type ProviderDescriptor = routing.ProviderEntry
type ExcludedRoute = routing.ExcludedRoute
type FilterReason = routing.FilterReason
type EndpointLoad = routing.EndpointLoad
type ModelEligibility = routing.ModelEligibility
type RouteCooldownKey = routing.RouteCooldownKey
type ProviderCreditExhaustedEvidence = routing.ProviderCreditExhaustedEvidence
type ProviderCredentialInvalidEvidence = routing.ProviderCredentialInvalidEvidence
type ProviderProbeUnreachableEvidence = routing.ProviderProbeUnreachableEvidence
type ProviderEligibilityOverride = routing.ProviderEligibilityOverride
type AttemptOutcome = routing.AttemptOutcome
type QuotaSignal = execmodel.QuotaSignal
type QuotaSnapshot = execmodel.QuotaStatus
type AccountSnapshot = execmodel.AccountSnapshot
type QuotaProbe = execmodel.QuotaProbe
type AccountProbe = execmodel.AccountProbe
type EndpointUtilization = endpoint.EndpointUtilization
type DiscoverySource = endpoint.Discovery
type DiscoverySnapshot = endpoint.ModelSnapshot
type CandidateRejection = routing.CandidateRejection
type CandidateRejectionReason = routing.CandidateRejectionReason
type NoViableCandidateError = routing.NoViableCandidateError
type ErrNoLiveProvider = routing.ErrNoLiveProvider
type ErrHarnessModelIncompatible = routing.ErrHarnessModelIncompatible
type ErrPolicyRequirementUnsatisfied = routing.ErrPolicyRequirementUnsatisfied
type ErrUnknownPolicy = routing.ErrUnknownPolicy
type ErrUnsatisfiablePin = routing.ErrUnsatisfiablePin
type ErrAllProvidersQuotaExhausted = routing.ErrAllProvidersQuotaExhausted

const (
	FilterReasonEligible                    = routing.FilterReasonEligible
	FilterReasonContextTooSmall             = routing.FilterReasonContextTooSmall
	FilterReasonNoToolSupport               = routing.FilterReasonNoToolSupport
	FilterReasonReasoningUnsupported        = routing.FilterReasonReasoningUnsupported
	FilterReasonUnhealthy                   = routing.FilterReasonUnhealthy
	FilterReasonScoredBelowTop              = routing.FilterReasonScoredBelowTop
	FilterReasonPinMismatch                 = routing.FilterReasonPinMismatch
	FilterReasonPowerMissing                = routing.FilterReasonPowerMissing
	FilterReasonBelowMinPower               = routing.FilterReasonBelowMinPower
	FilterReasonAboveMaxPower               = routing.FilterReasonAboveMaxPower
	FilterReasonExactPinOnly                = routing.FilterReasonExactPinOnly
	FilterReasonNotAutoRoutable             = routing.FilterReasonNotAutoRoutable
	FilterReasonQuotaExhausted              = routing.FilterReasonQuotaExhausted
	FilterReasonPolicyFiltered              = routing.FilterReasonPolicyFiltered
	FilterReasonProviderExcludedFromDefault = routing.FilterReasonProviderExcludedFromDefault
	FilterReasonMeteredOptInRequired        = routing.FilterReasonMeteredOptInRequired
	FilterReasonCallerExcluded              = routing.FilterReasonCallerExcluded
	FilterReasonEndpointUnreachable         = routing.FilterReasonEndpointUnreachable
	FilterReasonCredentialMissing           = routing.FilterReasonCredentialMissing
	FilterReasonCreditExhausted             = routing.FilterReasonCreditExhausted
	FilterReasonCredentialInvalid           = routing.FilterReasonCredentialInvalid
	FilterReasonProviderUnreachable         = routing.FilterReasonProviderUnreachable
)

// Resolve selects a route using the supplied snapshot.
func Resolve(req RouteRequest, snapshot RoutingSnapshot) (*RouteDecision, error) {
	return routing.Resolve(req, snapshot)
}
